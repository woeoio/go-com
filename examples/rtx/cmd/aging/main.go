//go:build windows

// aging 是 RTX sink 的 72 小时老化进程。
//
// 功能：
//   - 常驻 STA，订阅 RTXSAPIObj.OnRecvMessage + OnAppStop；
//   - 用一个 rtx-proto 长连接会话每 3 秒发一条 IM（不重复登录）；
//   - 收到事件后解析 Sender/Receivers/Content，并校验探针前缀；
//   - OnAppStop 事件驱动重连：退避后只 StartApp，绝不反注册/重订阅
//     （注册是持久化的，定时 UnRegister→Register 会让服务端应用爆满，见
//     D:/code/rtx/RTX-SDK-注册与重连避坑.md）；
//   - 输出 goroutine 与内存指标；Ctrl+C 或到达 -duration 后清理。
//
// 构建：
//
//	GOARCH=386 go build -o ../../../.tmp/rtx-aging.exe ./examples/rtx/cmd/aging
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	ole "github.com/go-ole/go-ole"
	oleutil "github.com/go-ole/go-ole/oleutil"

	"github.com/woeoio/go-com/sink"
)

const rootProgID = "RTXSAPIRootObj.RTXSAPIRootObj"

type options struct {
	duration      time.Duration
	sendEvery     time.Duration
	reconnectBase time.Duration // OnAppStop 后的重连退避基数
	reconnectMax  time.Duration // 退避上限
	reconnectTest time.Duration // >0 时每此周期主动触发一次 reconnect（自测钩子，默认关闭）
	statusEvery   time.Duration
	logPath       string
	rtxCli        string
	protoAddr     string
	loginUser     string
	loginPwd      string
	receiver      string
	server        string
	serverPort    int
	appGUID       string
	appName       string
	requestType   string
}

func envOr(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

func parseOpts() options {
	var o options
	flag.DurationVar(&o.duration, "duration", 72*time.Hour, "total run duration")
	flag.DurationVar(&o.sendEvery, "send-every", 3*time.Second, "IM send interval (long-lived rtxcli session)")
	flag.DurationVar(&o.reconnectBase, "reconnect-base", 5*time.Second, "backoff base after OnAppStop (StartApp-only, no re-register)")
	flag.DurationVar(&o.reconnectMax, "reconnect-max", 60*time.Second, "backoff ceiling")
	flag.DurationVar(&o.reconnectTest, "reconnect-test", 0, "self-test: trigger reconnect every this interval (0=disabled, real OnAppStop only)")
	flag.DurationVar(&o.statusEvery, "status-every", time.Minute, "status log interval")
	flag.StringVar(&o.logPath, "log", "", "log file path (default .tmp/rtx-aging-<timestamp>.log)")
	flag.StringVar(&o.rtxCli, "rtxcli", envOr("GOCOM_RTXCLI", `D:/code/rtx/rtx-proto/rtxclient/cmd/rtxcli/rtxcli.exe`), "rtxcli.exe path")
	flag.StringVar(&o.protoAddr, "proto-addr", envOr("GOCOM_RTX_PROTO_ADDR", "192.168.168.232:8000"), "rtx-proto ConnServer address")
	flag.StringVar(&o.loginUser, "user", envOr("GOCOM_RTX_E2E_USER", "Dong"), "rtx-proto login user")
	flag.StringVar(&o.loginPwd, "password", envOr("GOCOM_RTX_E2E_PASSWORD", "0"), "rtx-proto login password")
	flag.StringVar(&o.receiver, "receiver", envOr("GOCOM_RTX_E2E_RECEIVER", "dzh"), "IM receiver")
	flag.StringVar(&o.server, "server", envOr("GOCOM_RTX_SERVER", "192.168.168.232"), "RTX Server SDK address")
	flag.IntVar(&o.serverPort, "port", 8006, "RTX Server SDK port")
	flag.StringVar(&o.appGUID, "app-guid", "{9FEF6E5D-136C-4B2C-83A5-25B05FDBAC02}", "RTX app GUID")
	flag.StringVar(&o.appName, "app-name", "RTXSTestApp", "RTX app name")
	flag.StringVar(&o.requestType, "request-type", "Tencent.RTX.IM", "FilterRequestType")
	flag.Parse()
	if o.logPath == "" {
		o.logPath = ".tmp/rtx-aging-" + time.Now().Format("20060102-150405") + ".log"
	}
	return o
}

// RTX Server SDK 错误码（VB6 Err.Number，历史源码实测）。
const (
	errAppNotFound   = -12758      // 没有发现对应应用 → 才允许 RegisterApp
	errBadStartState = -2136340283 // 状态为错误启动 → 先 StopApp 再 StartApp
)

const dispEException = 0x80020009

// hresultFrom 从 error 提取 SDK 错误码。
// go-ole 对 IDispatch::Invoke 的异常返回 OleError{hr=DISP_E_EXCEPTION,
// subError=*EXCEPINFO}；真正的 SDK 码（如 -12758）在 EXCEPINFO.SCODE() 里。
func hresultFrom(err error) (int32, bool) {
	if err == nil {
		return 0, false
	}
	var oe *ole.OleError
	if errors.As(err, &oe) {
		code := uint32(oe.Code())
		if code == dispEException {
			// go-ole 把 EXCEPINFO 以值类型放进 SubError。
			if ei, ok := oe.SubError().(ole.EXCEPINFO); ok {
				return int32(ei.SCODE()), true
			}
		}
		return int32(code), true
	}
	return 0, false
}

func isAppNotFound(err error) bool {
	code, ok := hresultFrom(err)
	return ok && int64(code) == errAppNotFound
}

func isBadStartState(err error) bool {
	code, ok := hresultFrom(err)
	return ok && int64(code) == errBadStartState
}

func describeErr(op string, err error) error {
	if code, ok := hresultFrom(err); ok {
		return fmt.Errorf("%s: %w (hresult=%d / 0x%08X)", op, err, code, uint32(code))
	}
	return fmt.Errorf("%s: %w", op, err)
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

func (l *logger) close() {
	_ = l.file.Close()
}

func main() {
	o := parseOpts()
	log, err := newLogger(o.logPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open log:", err)
		os.Exit(1)
	}
	defer log.close()
	log.logf("aging start: duration=%s send-every=%s reconnect-base=%s reconnect-max=%s log=%s", o.duration, o.sendEvery, o.reconnectBase, o.reconnectMax, o.logPath)

	if _, err := os.Stat(o.rtxCli); err != nil {
		log.logf("FATAL: rtxcli 不存在: %s: %v", o.rtxCli, err)
		os.Exit(1)
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED)
	if hr != nil {
		log.logf("FATAL: CoInitializeEx: %v", hr)
		os.Exit(1)
	}
	defer ole.CoUninitialize()

	rootUnk, err := oleutil.CreateObject(rootProgID)
	if err != nil {
		log.logf("FATAL: CreateObject(RTXSAPIRootObj): %v", err)
		os.Exit(1)
	}
	defer rootUnk.Release()
	root, err := rootUnk.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		log.logf("FATAL: QueryInterface IDispatch: %v", err)
		os.Exit(1)
	}
	defer root.Release()

	v, err := oleutil.CallMethod(root, "CreateAPIObj")
	if err != nil {
		log.logf("FATAL: CreateAPIObj: %v", err)
		os.Exit(1)
	}
	api := v.ToIDispatch()
	if api == nil {
		v.Clear()
		log.logf("FATAL: CreateAPIObj 未返回 IDispatch")
		os.Exit(1)
	}
	api.AddRef()
	v.Clear()
	defer api.Release()

	props := []struct {
		name string
		val  interface{}
	}{
		{"ServerIP", o.server},
		{"ServerPort", int16(o.serverPort)},
		{"AppGUID", o.appGUID},
		{"AppName", o.appName},
		{"AppPriority", int32(0)},
		{"AppAction", int32(1)}, // AA_COPY
		{"FilterAppName", "All"},
		{"FilterRequestType", o.requestType},
		{"FilterResponseType", "none"},
		{"FilterSender", "anyone"},
		{"FilterReceiver", "anyone"},
		{"FilterReceiverState", "anystate"},
		{"FilterKey", ""},
	}
	for _, p := range props {
		if _, err := oleutil.PutProperty(api, p.name, p.val); err != nil {
			log.logf("FATAL: PutProperty(%s): %v", p.name, err)
			os.Exit(1)
		}
	}

	// 事件 IID 只在启动期发现一次并缓存。重订阅时如果重新发现，需要先
	// StopApp/UnRegisterApp，此时 RTXSAPIObj 的类型信息可能已失效
	// （0x800401FD TYPE_E_LIBNOTREGISTERED），导致 Subscribe 失败退出。
	eventIID, err := sink.DiscoverEventIIDFromDispatch(api)
	if err != nil {
		log.logf("FATAL: DiscoverEventIID: %v", err)
		os.Exit(1)
	}
	infos, err := sink.DiscoverDispatch(api)
	if err != nil {
		log.logf("FATAL: DiscoverDispatch: %v", err)
		os.Exit(1)
	}
	log.logf("event discovered: IID=%s", eventIID)
	onRecvDispID, onStopDispID := int32(0), int32(0)
	for _, info := range infos {
		if strings.EqualFold(info.Name, "OnRecvMessage") {
			onRecvDispID = info.DispID
		}
		if strings.EqualFold(info.Name, "OnAppStop") {
			onStopDispID = info.DispID
		}
	}
	if onRecvDispID == 0 {
		log.logf("FATAL: 未发现 OnRecvMessage: %+v", infos)
		os.Exit(1)
	}
	if onStopDispID == 0 {
		log.logf("FATAL: 未发现 OnAppStop（无法做事件驱动重连）: %+v", infos)
		os.Exit(1)
	}
	log.logf("event discovered: OnRecvMessage DispID=%d OnAppStop DispID=%d", onRecvDispID, onStopDispID)

	events := make(chan sink.Event, 256)
	stopSignal := make(chan int64, 8) // OnAppStop 的 iCode，由主 STA 线程消费
	makeHandlers := func() map[int32]sink.Handler {
		hs := make(map[int32]sink.Handler, len(infos))
		for _, info := range infos {
			dispID := info.DispID
			if dispID == onStopDispID {
				// OnAppStop：只投递退出码，不碰 COM 对象（Handler 跑在非 STA 线程）。
				hs[dispID] = func(_ context.Context, e sink.Event) error {
					var code int64
					if len(e.Args) > 0 {
						switch n := e.Args[0].Value.(type) {
						case int32:
							code = int64(n)
						case int64:
							code = n
						}
					}
					select {
					case stopSignal <- code:
					default:
					}
					return nil
				}
				continue
			}
			hs[dispID] = func(_ context.Context, e sink.Event) error {
				select {
				case events <- e:
				default:
				}
				return nil
			}
		}
		return hs
	}

	conn, err := sink.Subscribe(sink.Config{Dispatch: api, EventIID: eventIID, Handlers: makeHandlers(), Channel: 256})
	if err != nil {
		log.logf("FATAL: sink.Subscribe: %v", err)
		os.Exit(1)
	}
	registered, started := false, false
	cleanup := func() {
		if started {
			if rv, e := oleutil.CallMethod(api, "StopApp"); e == nil {
				rv.Clear()
			}
			started = false
		}
		// 注册是持久化的：进程退出不反注册，交服务端管理，避免反复注册造成应用爆满。
		if registered {
			log.logf("cleanup: 跳过 UnRegisterApp（注册持久化，交给服务端）")
		}
		_ = conn.Close()
	}
	defer cleanup()

	registerApp := func() error {
		if rv, e := oleutil.CallMethod(api, "RegisterApp"); e != nil {
			return describeErr("RegisterApp", e)
		} else {
			rv.Clear()
			registered = true
		}
		return nil
	}

	// startApp 遵循正确生命周期：优先 StartApp，只有「应用不存在」(-12758)
	// 才 RegisterApp 一次；「错误启动状态」(-2136340283) 先 StopApp 再启。
	// 绝不在重连时 UnRegisterApp —— 这正是之前 30 分钟定时重订阅崩溃的根因。
	startApp := func() error {
		rv, err := oleutil.CallMethod(api, "StartApp", "", int32(4))
		if err == nil {
			rv.Clear()
			started = true
			return nil
		}
		if isAppNotFound(err) {
			log.logf("StartApp 返回 -12758（应用不存在），RegisterApp 一次")
			if err := registerApp(); err != nil {
				return err
			}
			rv, err = oleutil.CallMethod(api, "StartApp", "", int32(4))
			if err != nil {
				return describeErr("StartApp(after RegisterApp)", err)
			}
			rv.Clear()
			started = true
			return nil
		}
		if isBadStartState(err) {
			log.logf("StartApp 返回 -2136340283（错误启动状态），StopApp 后重试")
			if rv, e := oleutil.CallMethod(api, "StopApp"); e == nil {
				rv.Clear()
			}
			rv, err = oleutil.CallMethod(api, "StartApp", "", int32(4))
			if err != nil {
				return describeErr("StartApp(after StopApp)", err)
			}
			rv.Clear()
			started = true
			return nil
		}
		return describeErr("StartApp", err)
	}
	if err := startApp(); err != nil {
		log.logf("FATAL: %v", err)
		os.Exit(1)
	}
	log.logf("app started: %s:%d (registered=%v)", o.server, o.serverPort, registered)

	// 单一长连接 rtxcli：登录一次，持续高频发消息，避免每轮 15s 登录开销。
	prefix := "AGING-" + time.Now().Format("20060102-150405")
	senderCtx, senderCancel := context.WithCancel(context.Background())
	defer senderCancel()
	senderArgs := []string{
		"-addr", o.protoAddr,
		"-user", o.loginUser,
		"-password", o.loginPwd,
		"-to", o.receiver,
		"-text", "aging",
		"-prefix", prefix,
		"-interval", o.sendEvery.String(),
		"-run-duration", o.duration.String(),
		"-repeat",
	}
	senderCmd := exec.CommandContext(senderCtx, o.rtxCli, senderArgs...)
	senderCmd.Dir = filepath.Dir(o.rtxCli)
	pr, pw := io.Pipe()
	senderCmd.Stdout = pw
	senderCmd.Stderr = pw

	// os.Exit 会跳过 defer， senderCancel 必须显式调用，否则 FATAL 时
	// rtxcli 子进程会变成孤儿继续发消息（曾留下 PID 残留）。
	fail := func(format string, args ...any) {
		senderCancel()
		log.logf("FATAL: "+format, args...)
		os.Exit(1)
	}

	if err := senderCmd.Start(); err != nil {
		fail("start rtxcli: %v", err)
	}
	log.logf("sender started: prefix=%s interval=%s", prefix, o.sendEvery)

	sendTextRe := regexp.MustCompile(`SEND text=(\S+)`)
	sendCh := make(chan string, 16)
	go func() {
		scanner := bufio.NewScanner(pr)
		for scanner.Scan() {
			line := scanner.Text()
			if m := sendTextRe.FindStringSubmatch(line); len(m) == 2 {
				select {
				case sendCh <- m[1]:
				default:
				}
				log.logf("sender: %s", line)
				continue
			}
			if strings.Contains(line, "session ready") || strings.Contains(line, "0412 accepted") ||
				strings.Contains(line, "Dial failed") || strings.Contains(line, "err=") && !strings.Contains(line, "err=<nil>") {
				log.logf("sender: %s", line)
			}
		}
		_ = pr.Close()
	}()
	senderDone := make(chan error, 1)
	go func() {
		err := senderCmd.Wait()
		_ = pw.Close()
		senderDone <- err
	}()

	txtRe := regexp.MustCompile(`<Txt>(.*?)</Txt>`)
	releaseEventArgs := func(e sink.Event) {
		for _, a := range e.Args {
			switch obj := a.Value.(type) {
			case *ole.IDispatch:
				obj.Release()
			case *ole.IUnknown:
				obj.Release()
			}
		}
	}
	logEvent := func(e sink.Event) {
		defer releaseEventArgs(e)
		if len(e.Args) == 0 {
			log.logf("event DispID=%d Name=%s no args", e.DispID, e.Name)
			return
		}
		msg, ok := e.Args[0].Value.(*ole.IDispatch)
		if !ok || msg == nil {
			log.logf("event DispID=%d arg=%T", e.DispID, e.Args[0].Value)
			return
		}
		fields := map[string]string{}
		for _, name := range []string{"Sender", "Receivers", "Content"} {
			val, err := oleutil.GetProperty(msg, name)
			if err != nil {
				log.logf("GetProperty(%s): %v", name, err)
				continue
			}
			fields[name] = variantText(val.Value())
			val.Clear()
		}
		text := fields["Content"]
		if m := txtRe.FindStringSubmatch(text); len(m) == 2 {
			text = m[1]
		}
		if len(text) > 160 {
			text = text[:160] + "..."
		}
		hit := strings.Contains(fields["Content"], prefix)
		log.logf("event DispID=%d Sender=%s Receivers=%s Text=%q prefixHit=%v", e.DispID, fields["Sender"], fields["Receivers"], text, hit)
	}

	var reconnectTest <-chan time.Time
	if o.reconnectTest > 0 {
		t := time.NewTicker(o.reconnectTest)
		defer t.Stop()
		reconnectTest = t.C
		log.logf("reconnect self-test enabled: every %s", o.reconnectTest)
	}
	statusTick := time.NewTicker(o.statusEvery)
	defer statusTick.Stop()
	pumpTick := time.NewTicker(time.Millisecond)
	defer pumpTick.Stop()
	deadline := time.NewTimer(o.duration)
	defer deadline.Stop()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	sent, received := 0, 0
	backoff := o.reconnectBase
	reconnects := 0
	status := func() {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		log.logf("status sent=%d received=%d reconnects=%d goroutines=%d heapAlloc=%.1fMB sys=%.1fMB backlog=%d",
			sent, received, reconnects, runtime.NumGoroutine(), float64(ms.HeapAlloc)/(1<<20),
			float64(ms.Sys)/(1<<20), conn.Backlog())
	}

	stopping := false
	reconnect := func(iCode int64) {
		timer := time.NewTimer(backoff)
		defer timer.Stop()
		<-timer.C // 退避等待；不消费 senderDone，避免主循环漏掉 sender 退出信号
		reconnects++
		log.logf("OnAppStop iCode=%d → reconnect#%d: StartApp（退避 %s，不反注册不重订阅）", iCode, reconnects, backoff)
		if err := startApp(); err != nil {
			next := backoff * 2
			if next > o.reconnectMax {
				next = o.reconnectMax
			}
			log.logf("reconnect failed: %v；下次退避 %s", err, next)
			backoff = next
			return
		}
		log.logf("reconnect ok")
		backoff = o.reconnectBase // 成功后重置退避
	}

	for {
		select {
		case <-pumpTick.C:
			// RTXSAPIObj 事件经 STA 消息队列投递，必须在创建/订阅线程泵消息。
			sink.PumpSTA()

		case text := <-sendCh:
			sent++
			log.logf("probe registered: %s", text)

		case e := <-events:
			received++
			logEvent(e)

		case iCode := <-stopSignal:
			// OnAppStop 事件驱动：退避后只 StartApp，绝不 UnRegisterApp/重订阅。
			// 注意 conn 保持订阅不动——SDK 应用启停不影响 IConnectionPoint 订阅。
			reconnect(iCode)

		case <-reconnectTest:
			// 自测钩子：模拟 OnAppStop 已触发，验证 StartApp-only 重连链路。
			reconnect(-1) // -1 = 测试注入的伪 iCode

		case err := <-senderDone:
			log.logf("sender exited err=%v", err)
			if !stopping {
				fail("sender 提前退出，老化停止")
			}
			return

		case <-statusTick.C:
			status()

		case <-sigCh:
			log.logf("signal received, stopping")
			stopping = true
			senderCancel()
			return

		case <-deadline.C:
			log.logf("duration reached, stopping")
			stopping = true
			senderCancel()
			return
		}
	}
}

func variantText(v interface{}) string {
	switch n := v.(type) {
	case nil:
		return ""
	case string:
		return n
	case int32:
		return fmt.Sprintf("%d", n)
	case int64:
		return fmt.Sprintf("%d", n)
	case int:
		return fmt.Sprintf("%d", n)
	default:
		return fmt.Sprintf("%v", n)
	}
}
