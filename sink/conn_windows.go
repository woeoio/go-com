//go:build windows

package sink

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	ole "github.com/go-ole/go-ole"

	"github.com/woeoio/go-com/internal/comerr"
	"github.com/woeoio/go-com/vtable"
)

var (
	ErrClosed     = errors.New("sink: connection closed")
	ErrNoEventIID = errors.New("sink: event IID not found; pass Config.EventIID")
	ErrBadConfig  = errors.New("sink: invalid config")
)

// coInitSFalse 识别 CoInitializeEx 的“本线程已初始化”返回值。
// go-ole v1.3.0 把它包装成 *ole.OleError{Code:1}，Error() 文本却是
// “函数不正确。”（FormatMessage 把 HRESULT 1 当 Win32 错误码），
// 不能只靠 comerr.CodeOf（只认 comerr.Error）或字符串判断。
func coInitSFalse(err error) bool {
	if err == nil {
		return false
	}
	if comerr.CodeOf(err) == comerr.S_FALSE {
		return true
	}
	var oe *ole.OleError
	if errors.As(err, &oe) && oe.Code() == 1 {
		return true
	}
	return err.Error() == "S_FALSE"
}

// sinkObject 是送到 COM 的事件接收器：vtable.DispatchObject 必须是第一个字段。
type sinkObject struct {
	vtable.DispatchObject
	conn *Conn
}

// Conn 是一条已建立的事件订阅。Close 后不可复用。
type Conn struct {
	disp     *ole.IDispatch
	point    *ole.IConnectionPoint
	cookie   uint32
	sinkObj  *sinkObject
	events       chan Event
	handlers     map[int32]Handler
	syncHandlers map[int32]SyncHandler
	names        map[int32]string

	closed    int32
	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup

	// 拥有 COM 初始化：true 表示本 Conn 调用了 CoInitialize，Close 时要 CoUninitialize
	ownsCOM bool
	// 拥有事件源对象：true 表示 disp 由 Subscribe 创建（ProgID/CLSID），Close 时释放；
	// cfg.Dispatch 借出的对象为 false，由调用方负责释放。
	ownsDisp bool
}

// Subscribe 创建对象、发现事件、建立连接、启动事件泵。
// 必须在 STA 线程调用（内部会 CoInitialize）。
func Subscribe(cfg Config) (*Conn, error) {
	if cfg.Channel <= 0 {
		cfg.Channel = 1024
	}
	if len(cfg.Handlers) == 0 && len(cfg.SyncHandlers) == 0 {
		return nil, ErrBadConfig
	}

	// 1. COM 初始化（STA）
	hr := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if hr != nil && !coInitSFalse(hr) {
		return nil, fmt.Errorf("sink: CoInitializeEx: %w", hr)
	}
	ownsCOM := hr == nil

	// 2. 获取事件源 IDispatch
	// ownsDisp 区分所有权：cfg.Dispatch 是调用方借出的对象，Close 不释放；
	// ProgID/CLSID 路径由本函数创建，Close 必须释放。借出对象被误释放会导致
	// 再次 Subscribe 时 QueryInterface(IConnectionPointContainer) 报 E_NOINTERFACE。
	var disp *ole.IDispatch
	var err error
	ownsDisp := false
	if cfg.Dispatch != nil {
		var ok bool
		disp, ok = cfg.Dispatch.(*ole.IDispatch)
		if !ok {
			return nil, ErrBadConfig
		}
	} else if cfg.ProgID != "" {
		disp, err = createFromProgID(cfg.ProgID)
		ownsDisp = err == nil
	} else if cfg.CLSID != "" {
		disp, err = createFromCLSID(cfg.CLSID)
		ownsDisp = err == nil
	} else {
		err = ErrBadConfig
	}
	if err != nil {
		if ownsCOM {
			ole.CoUninitialize()
		}
		return nil, fmt.Errorf("sink: create object: %w", err)
	}
	if disp == nil {
		if ownsCOM {
			ole.CoUninitialize()
		}
		return nil, ErrBadConfig
	}

	// 3. 发现事件 IID 与 DISPID 名称表
	iidStr := cfg.EventIID
	var discovered []EventInfo
	if iidStr == "" {
		iidStr, discovered, err = discoverEvent(disp)
		if err != nil {
			if ownsDisp {
				disp.Release()
			}
			if ownsCOM {
				ole.CoUninitialize()
			}
			return nil, err
		}
	}
	iid, err := ole.CLSIDFromString(iidStr)
	if err != nil {
		if ownsDisp {
			disp.Release()
		}
		if ownsCOM {
			ole.CoUninitialize()
		}
		return nil, fmt.Errorf("sink: bad EventIID %q: %w", iidStr, err)
	}

	// 4. 构造 Conn 与 sink 对象
	c := &Conn{
		disp:         disp,
		ownsDisp:     ownsDisp,
		events:       make(chan Event, cfg.Channel),
		handlers:     make(map[int32]Handler, len(cfg.Handlers)),
		syncHandlers: make(map[int32]SyncHandler, len(cfg.SyncHandlers)),
		names:        make(map[int32]string, len(cfg.Handlers)+len(cfg.SyncHandlers)+len(discovered)),
		done:         make(chan struct{}),
		ownsCOM:      ownsCOM,
	}
	for _, info := range discovered {
		c.names[info.DispID] = info.Name
	}
	for id, h := range cfg.Handlers {
		c.handlers[id] = h
	}
	for id, h := range cfg.SyncHandlers {
		c.syncHandlers[id] = h
	}

	c.sinkObj = &sinkObject{conn: c}
	c.sinkObj.Init(vtable.Config{
		IID:    iid,
		Invoke: c.onInvoke,
		GetIDs: c.onGetIDs,
	})

	// 5. 建立连接点订阅
	point, cookie, err := advise(disp, iid, c.sinkObj.AsUnknown())
	if err != nil {
		c.sinkObj.Release()
		if ownsDisp {
			disp.Release()
		}
		if ownsCOM {
			ole.CoUninitialize()
		}
		return nil, fmt.Errorf("sink: advise: %w", err)
	}
	c.point = point
	c.cookie = cookie

	// 6. 启动事件泵（在工作 goroutine 上跑处理器，COM 回调线程只塞 channel）
	c.wg.Add(1)
	go c.pump()

	return c, nil
}

// onInvoke 是 COM 事件回调（运行在 COM/STA 线程）。
// 纪律：异步路径只做参数解析 + 塞 channel；同步路径直接调用 SyncHandler，
// 二者都绝不在本线程做慢操作。同步处理器由业务保证快速返回（用于回写 [out] 参数）。
func (c *Conn) onInvoke(this *vtable.DispatchObject, dispID int32, flags int16, params *vtable.RawDISPPARAMS) int32 {
	if atomic.LoadInt32(&c.closed) != 0 {
		return comerr.S_OK
	}
	// 同步处理器优先：在 COM 回调线程内直接执行，使 [out] 参数回写赶在 Invoke 返回前生效。
	if sh := c.syncHandlers[dispID]; sh != nil {
		_ = sh(context.Background(), newSyncEvent(dispID, c.names[dispID], params))
		return comerr.S_OK
	}
	if _, ok := c.handlers[dispID]; !ok {
		return comerr.S_OK // 未订阅的事件直接忽略，不报错干扰事件源
	}
	e := Event{
		DispID: dispID,
		Name:   c.names[dispID],
		Args:   convertArgs(params),
	}
	select {
	case c.events <- e:
		return comerr.S_OK
	default:
		// 背压：channel 满，丢弃并返回 S_FALSE（不阻塞 COM 线程）
		return comerr.S_FALSE
	}
}

func (c *Conn) onGetIDs(_ *vtable.DispatchObject, names []string) map[string]int32 {
	return nil // 事件订阅通常不需要按名字分派
}

// pump 在独立 goroutine 上顺序执行处理器。
func (c *Conn) pump() {
	defer c.wg.Done()
	// done 由 Close 关闭；pump 不能再 close，否则 Close 会 panic。
	ctx := context.Background()
	for {
		select {
		case e := <-c.events:
			if h := c.handlers[e.DispID]; h != nil {
				_ = h(ctx, e)
			}
		case <-c.done:
			return
		}
	}
}

// Close 退订并释放所有 COM 引用；幂等。
func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		atomic.StoreInt32(&c.closed, 1)
		close(c.done)
		c.wg.Wait()
		// 从 channel 里 drain 掉残留事件（pump 已停）
		for len(c.events) > 0 {
			<-c.events
		}
		_ = unadvise(c.point, c.cookie)
		c.sinkObj.Release()
		if c.ownsDisp {
			c.disp.Release()
		}
		if c.ownsCOM {
			ole.CoUninitialize()
		}
	})
	return err
}

// Wait 阻塞直到事件泵退出。
func (c *Conn) Wait() error {
	<-c.done
	return nil
}

// Running 报告连接是否仍在运行。
func (c *Conn) Running() bool { return atomic.LoadInt32(&c.closed) == 0 }

// Backlog 返回当前待处理事件数（用于健康指标）。
func (c *Conn) Backlog() int { return len(c.events) }

// drainTimeout 供测试/长稳使用：等待堆积事件排空，超时返回错误。
func (c *Conn) drainTimeout(d time.Duration) error {
	deadline := time.Now().Add(d)
	for len(c.events) > 0 {
		if time.Now().After(deadline) {
			return fmt.Errorf("sink: drain timeout, %d events left", len(c.events))
		}
		runtime.Gosched()
		time.Sleep(time.Millisecond)
	}
	return nil
}
