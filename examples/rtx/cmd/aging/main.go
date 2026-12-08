//go:build windows

// aging 是 RTX sink 的 72 小时老化进程。
//
// 功能：
//   - 常驻 STA，订阅 RTXSAPIObj.OnRecvMessage；
//   - 用一个 rtx-proto 长连接会话每 3 秒发一条 IM（不重复登录）；
//   - 收到事件后解析 Sender/Receivers/Content，并校验探针前缀；
//   - 周期性重订阅 / 重注册，输出 goroutine 与内存指标；
//   - Ctrl+C 或到达 -duration 后清理。
//
// 构建：
//
//	GOARCH=386 go build -o ../../../.tmp/rtx-aging.exe ./examples/rtx/cmd/aging
package main

import (
	"bufio"
	"context"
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
	duration    time.Duration
	sendEvery   time.Duration
	resubEvery  time.Duration
	statusEvery time.Duration
	logPath     string
	rtxCli      string
	protoAddr   string
	loginUser   string
	loginPwd    string
	receiver    string
	server      string
	serverPort  int
	appGUID     string
	appName     string
	requestType string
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
	flag.DurationVar(&o.resubEvery, "resubscribe-every", 30*time.Minute, "interval for unsubscribe/resubscribe cycle")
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
	log.logf("aging start: duration=%s send-every=%s resub-every=%s log=%s", o.duration, o.sendEvery, o.resubEvery, o.logPath)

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
	onRecvDispID := int32(0)
	for _, info := range infos {
		if strings.EqualFold(info.Name, "OnRecvMessage") {
			onRecvDispID = info.DispID
		}
	}
	if onRecvDispID == 0 {
		log.logf("FATAL: 未发现 OnRecvMessage: %+v", infos)
		os.Exit(1)
	}
	log.logf("event discovered: OnRecvMessage DispID=%d", onRecvDispID)

	events := make(chan sink.Event, 256)
	makeHandlers := func() map[int32]sink.Handler {
		hs := make(map[int32]sink.Handler, len(infos))
		for _, info := range infos {
			hs[info.DispID] = func(_ context.Context, e sink.Event) error {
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
		if registered {
			if rv, e := oleutil.CallMethod(api, "UnRegisterApp"); e == nil {
				rv.Clear()
			}
			registered = false
		}
		_ = conn.Close()
	}
	defer cleanup()

	startApp := func() error {
		if rv, e := oleutil.CallMethod(api, "RegisterApp"); e != nil {
			return fmt.Errorf("RegisterApp: %w", e)
		} else {
			rv.Clear()
			registered = true
		}
		if rv, e := oleutil.CallMethod(api, "StartApp", "", int32(4)); e != nil {
			return fmt.Errorf("StartApp: %w", e)
		} else {
			rv.Clear()
			started = true
		}
		return nil
	}
	if err := startApp(); err != nil {
		log.logf("FATAL: %v", err)
		os.Exit(1)
	}
	log.logf("app registered and started: %s:%d", o.server, o.serverPort)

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

	resubTick := time.NewTicker(o.resubEvery)
	defer resubTick.Stop()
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
	status := func() {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		log.logf("status sent=%d received=%d goroutines=%d heapAlloc=%.1fMB sys=%.1fMB backlog=%d",
			sent, received, runtime.NumGoroutine(), float64(ms.HeapAlloc)/(1<<20),
			float64(ms.Sys)/(1<<20), conn.Backlog())
	}

	stopping := false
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

		case err := <-senderDone:
			log.logf("sender exited err=%v", err)
			if !stopping {
				fail("sender 提前退出，老化停止")
			}
			return

		case <-resubTick.C:
			log.logf("resubscribe begin")
			if started {
				if rv, e := oleutil.CallMethod(api, "StopApp"); e == nil {
					rv.Clear()
				}
				started = false
			}
			if registered {
				if rv, e := oleutil.CallMethod(api, "UnRegisterApp"); e == nil {
					rv.Clear()
				}
				registered = false
			}
			_ = conn.Close()
			conn, err = sink.Subscribe(sink.Config{Dispatch: api, EventIID: eventIID, Handlers: makeHandlers(), Channel: 256})
			if err != nil {
				fail("resubscribe failed: %v", err)
			}
			if err := startApp(); err != nil {
				fail("restart app failed: %v", err)
			}
			log.logf("resubscribe done")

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
