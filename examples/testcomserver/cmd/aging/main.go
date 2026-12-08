//go:build windows

// aging 是 go-com sink 在干净环境（go-ole 官方 test-com-server）里的 72 小时长稳进程。
//
// 与 rtx/cmd/aging 的关键差异：
//   - 不需要 rtxcli 子进程 / 网络 / RegisterApp：事件靠自己调 FireEvent() 触发；
//   - test-com-server 的 OnEvent 是同 STA 同线程同步回调（见 s2_event_test.go），
//     不走跨 apartment 消息队列，因此不需要 PumpSTA()；
//   - 没有服务端注册持久化问题，Close/Subscribe 不产生僵尸注册记录。
//
// 功能：
//   - STA 常驻，订阅 TestCOM.Interface.ConnectionPoint 的 OnEvent(DispID=1)；
//   - 每 -fire-every 调一次 FireEvent()，校验回调参数值 == 999；
//   - 每 -resub-every 做一次 Close/Subscribe（复用同一 IDispatch，不重新发现 IID）；
//   - 每 -status-every 输出 fired/received/goroutine/heap/backlog；
//   - Ctrl+C 或到达 -duration 后清理。
//
// 构建（必须 386：test-com-server 是 .NET x86 comhost，注册在 32 位视图）：
//
//	GOARCH=386 go build -o ../../../.tmp/testcom-aging.exe ./examples/testcomserver/cmd/aging
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	ole "github.com/go-ole/go-ole"
	oleutil "github.com/go-ole/go-ole/oleutil"

	"github.com/woeoio/go-com/sink"
)

const (
	testProgID    = "TestCOM.Interface.ConnectionPoint"
	testEventIID  = "{A1B2C3D4-3333-3333-3333-00000000000F}"
	onEventDisp   = int32(1)
	expectedValue = int64(999)
)

type options struct {
	duration    time.Duration
	fireEvery   time.Duration
	resubEvery  time.Duration
	statusEvery time.Duration
	logPath     string
}

func parseOpts() options {
	var o options
	flag.DurationVar(&o.duration, "duration", 72*time.Hour, "total run duration")
	flag.DurationVar(&o.fireEvery, "fire-every", 3*time.Second, "FireEvent interval")
	flag.DurationVar(&o.resubEvery, "resubscribe-every", 30*time.Minute, "interval for Close/Subscribe cycle")
	flag.DurationVar(&o.statusEvery, "status-every", time.Minute, "status log interval")
	flag.StringVar(&o.logPath, "log", "", "log file path (default .tmp/testcom-aging-<timestamp>.log)")
	flag.Parse()
	if o.logPath == "" {
		o.logPath = ".tmp/testcom-aging-" + time.Now().Format("20060102-150405") + ".log"
	}
	return o
}

type logger struct {
	mu   sync.Mutex
	file *os.File
}

func newLogger(path string) (*logger, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &logger{file: f}, nil
}

func (l *logger) logf(format string, args ...any) {
	line := fmt.Sprintf("[%s] %s\n", time.Now().Format("2006-01-02 15:04:05.000"), fmt.Sprintf(format, args...))
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Print(line)
	_, _ = l.file.WriteString(line)
	_ = l.file.Sync()
}

func (l *logger) close() { _ = l.file.Close() }

func initCOM() (bool, error) {
	err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if err != nil {
		if e, ok := err.(*ole.OleError); ok && e.Code() == 1 {
			return false, nil // S_FALSE: 本线程已初始化
		}
		if err.Error() == "S_FALSE" {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// createTestObject 创建 ConnectionPoint 对象并返回 IDispatch（调用方负责 Release）。
func createTestObject() (*ole.IDispatch, error) {
	if _, err := initCOM(); err != nil {
		return nil, fmt.Errorf("CoInitializeEx: %w", err)
	}
	unk, err := oleutil.CreateObject(testProgID)
	if err != nil {
		return nil, fmt.Errorf("CreateObject(%s): %w", testProgID, err)
	}
	defer unk.Release()
	disp, err := unk.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return nil, fmt.Errorf("QueryInterface IDispatch: %w", err)
	}
	return disp, nil
}

func fireEvent(disp *ole.IDispatch) error {
	_, err := oleutil.CallMethod(disp, "FireEvent")
	return err
}

func main() {
	o := parseOpts()
	log, err := newLogger(o.logPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open log:", err)
		os.Exit(1)
	}
	defer log.close()
	log.logf("testcom aging start: duration=%s fire-every=%s resub-every=%s log=%s",
		o.duration, o.fireEvery, o.resubEvery, o.logPath)

	// test-com-server 是同 STA 同线程同步回调，必须在创建对象的线程上 LockOSThread，
	// 否则 FireEvent 的回调线程与 sink 状态不在同一 OS 线程。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ownsCOM, err := initCOM()
	if err != nil {
		log.logf("FATAL: CoInitializeEx: %v", err)
		os.Exit(1)
	}
	if ownsCOM {
		defer ole.CoUninitialize()
	}

	disp, err := createTestObject()
	if err != nil {
		log.logf("FATAL: %v", err)
		os.Exit(1)
	}
	// disp 借给 Subscribe（ownsDisp=false），Close 不会释放；结束时由这里统一释放。
	defer disp.Release()

	mismatches := make(chan int64, 16)
	var received atomic.Int64
	makeHandlers := func() map[int32]sink.Handler {
		return map[int32]sink.Handler{
			onEventDisp: func(_ context.Context, e sink.Event) error {
				received.Add(1)
				if len(e.Args) == 0 {
					log.logf("event DispID=%d no args", e.DispID)
					return nil
				}
				var got int64
				switch n := e.Args[0].Value.(type) {
				case int32:
					got = int64(n)
				case int64:
					got = n
				case int:
					got = int64(n)
				case uint32:
					got = int64(n)
				case uint64:
					got = int64(n)
				default:
					log.logf("event arg type=%T (not integer)", e.Args[0].Value)
					return nil
				}
				if got != expectedValue {
					select {
					case mismatches <- got:
					default:
					}
					log.logf("MISMATCH OnEvent(%d), want %d", got, expectedValue)
				}
				return nil
			},
		}
	}

	conn, err := sink.Subscribe(sink.Config{
		Dispatch: disp,
		EventIID: testEventIID,
		Handlers: makeHandlers(),
		Channel:  256,
	})
	if err != nil {
		log.logf("FATAL: sink.Subscribe: %v", err)
		os.Exit(1)
	}
	defer conn.Close()
	log.logf("subscribed: ProgID=%s EventIID=%s DispID=%d", testProgID, testEventIID, onEventDisp)

	fireTick := time.NewTicker(o.fireEvery)
	defer fireTick.Stop()
	resubTick := time.NewTicker(o.resubEvery)
	defer resubTick.Stop()
	statusTick := time.NewTicker(o.statusEvery)
	defer statusTick.Stop()
	deadline := time.NewTimer(o.duration)
	defer deadline.Stop()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	fired := 0
	status := func() {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		log.logf("status fired=%d received=%d goroutines=%d heapAlloc=%.1fMB sys=%.1fMB backlog=%d",
			fired, received.Load(), runtime.NumGoroutine(), float64(ms.HeapAlloc)/(1<<20),
			float64(ms.Sys)/(1<<20), conn.Backlog())
	}

	for {
		select {
		case <-fireTick.C:
			// 同步回调：FireEvent 返回前 handler 已把结果写入 channel/mismatch。
			if err := fireEvent(disp); err != nil {
				log.logf("FATAL: FireEvent: %v", err)
				os.Exit(1)
			}
			fired++

		case got := <-mismatches:
			log.logf("FATAL: 收到错误事件值 %d（期望 %d），老化停止", got, expectedValue)
			os.Exit(1)

		case <-resubTick.C:
			log.logf("resubscribe begin")
			_ = conn.Close()
			conn, err = sink.Subscribe(sink.Config{
				Dispatch: disp,
				EventIID: testEventIID,
				Handlers: makeHandlers(),
				Channel:  256,
			})
			if err != nil {
				log.logf("FATAL: resubscribe failed: %v", err)
				os.Exit(1)
			}
			log.logf("resubscribe done")

		case <-statusTick.C:
			status()

		case <-sigCh:
			log.logf("signal received, stopping")
			return

		case <-deadline.C:
			log.logf("duration reached, stopping")
			return
		}
	}
}
