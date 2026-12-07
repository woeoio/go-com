//go:build windows && integration

package testcomserver

import (
	"strings"
	"testing"

	"github.com/woeoio/go-com/sink"
)

// TestS1Connect 是 010 文档 S1 阶段的基础连通判据：
// 用 go-ole 创建 TestCOM.Interface.ConnectionPoint，调 QueryValue() 应返回 999。
//
// 前置：python register_hklm.py install + .NET x86 runtime（见 README.md）
// 运行：GOARCH=386 go test -tags=integration -v ./examples/testcomserver
func TestS1Connect(t *testing.T) {
	disp, err := createTestObject()
	if err != nil {
		t.Skipf("test-com-server 未就绪（环境阻塞，见 README.md）: %v", err)
	}
	defer disp.Release()

	val, err := callQueryValue(disp)
	if err != nil {
		t.Fatalf("QueryValue 调用失败: %v", err)
	}
	if val != 999 {
		t.Errorf("QueryValue() = %d, want 999", val)
	}
	t.Logf("S1 PASS: QueryValue()=999")

	// S2：comhost 没注册 TypeLib，但连接点枚举能拿到事件 IID。
	iid, err := sink.DiscoverEventIID("TestCOM.Interface.ConnectionPoint")
	if err != nil {
		t.Fatalf("S2 DiscoverEventIID 失败: %v", err)
	}
	if !strings.EqualFold(iid, TestEventIID) {
		t.Fatalf("S2 EventIID = %s, want %s", iid, TestEventIID)
	}
	t.Logf("S2 PASS: 连接点自动发现 EventIID=%s", iid)
}

// TestS1RTXFallback 用真实 RTX 组件验证 go-ole 基础调用（S1 实质目标的备用路径）。
// RTX 组件是 32 位，必须 GOARCH=386 运行。
func TestS1RTXFallback(t *testing.T) {
	disp, err := createRTXObject()
	if err != nil {
		t.Skipf("RTX 组件未注册或位数不匹配（需 GOARCH=386）: %v", err)
	}
	defer disp.Release()
	t.Log("S1 PASS: RTXSAPIRootObj.RTXSAPIRootObj 创建成功，go-ole 基础调用可用")
}
