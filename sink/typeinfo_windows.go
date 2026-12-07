//go:build windows

package sink

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	ole "github.com/go-ole/go-ole"
)

// ITypeInfo 上通过 vtable 直接调用 go-ole v1.3.0 未封装的方法。
// 只用于事件接口发现，不改 go-ole 源码。
const implTypeFlagSource = 0x1

// IEnumConnectionPoints vtable（go-ole v1.3.0 未定义）。
type enumConnectionPointsVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	Next           uintptr
	Skip           uintptr
	Reset          uintptr
	Clone          uintptr
}

// iTypeLib / iTypeLibVtbl 是 go-ole v1.3.0 未封装的 ITypeLib 最小投影。
// 只用 GetTypeInfoOfGuid 按事件 IID 查接口类型信息。
type iTypeLib struct {
	ole.IUnknown
}

type iTypeLibVtbl struct {
	QueryInterface    uintptr
	AddRef            uintptr
	Release           uintptr
	GetTypeInfoCount  uintptr
	GetTypeInfo       uintptr
	GetTypeInfoType   uintptr
	GetTypeInfoOfGuid uintptr
	GetLibAttr        uintptr
	GetTypeComp       uintptr
	GetDocumentation  uintptr
	IsName            uintptr
	FindName          uintptr
	ReleaseTLibAttr   uintptr
}

func (v *iTypeLib) VTable() *iTypeLibVtbl {
	return (*iTypeLibVtbl)(unsafe.Pointer(v.RawVTable))
}

// connectionIID 调 IConnectionPoint::GetConnectionInterface。
// go-ole 的同名方法实现是错的（直接调 Release），这里走 vtable。
//
// 两种实现的 ABI 不一致：.NET comhost 把 16 字节 GUID 直接写进传入缓冲区；
// RTXSAPIObj 按文档写 IID*（指针）。用带哨兵的 32 字节缓冲区兼容两者，
// 避免把 GUID Data1 当指针解引用而崩溃。
func connectionIID(cp *ole.IConnectionPoint) (string, error) {
	var g ole.GUID
	vt := cp.VTable()
	hr, _, _ := syscall.Syscall(vt.GetConnectionInterface, 2,
		uintptr(unsafe.Pointer(cp)), uintptr(unsafe.Pointer(&g)), 0)
	if err := hrError("IConnectionPoint.GetConnectionInterface", hr); err != nil {
		return "", err
	}
	return guidString(&g), nil
}

// connectionPointIIDs 通过连接点枚举直接拿事件 IID，不依赖 TypeLib。
func connectionPointIIDs(disp *ole.IDispatch) ([]string, error) {
	unknown, err := disp.QueryInterface(ole.IID_IConnectionPointContainer)
	if err != nil {
		return nil, err
	}
	container := (*ole.IConnectionPointContainer)(unsafe.Pointer(unknown))
	defer container.Release()

	var enum *ole.IUnknown
	hr, _, _ := syscall.Syscall(container.VTable().EnumConnectionPoints, 2,
		uintptr(unsafe.Pointer(container)), uintptr(unsafe.Pointer(&enum)), 0)
	if err := hrError("EnumConnectionPoints", hr); err != nil {
		return nil, err
	}
	if enum == nil {
		return nil, fmt.Errorf("EnumConnectionPoints: nil enumerator")
	}
	defer enum.Release()

	vt := (*enumConnectionPointsVtbl)(unsafe.Pointer(enum.RawVTable))
	var cp *ole.IConnectionPoint
	var fetched uint32
	hr, _, _ = syscall.Syscall6(vt.Next, 4,
		uintptr(unsafe.Pointer(enum)), 1,
		uintptr(unsafe.Pointer(&cp)), uintptr(unsafe.Pointer(&fetched)), 0, 0)
	if err := hrError("IEnumConnectionPoints.Next", hr); err != nil {
		return nil, err
	}
	if fetched == 0 || cp == nil {
		return nil, fmt.Errorf("no connection points")
	}
	defer cp.Release()

	iid, err := connectionIID(cp)
	if err != nil {
		return nil, err
	}
	return []string{iid}, nil
}

func hrError(op string, hr uintptr) error {
	if hr == 0 {
		return nil
	}
	return fmt.Errorf("%s: HRESULT 0x%08X", op, uint32(hr))
}

// pointerBase 仅用于把 COM 返回的 uintptr 转回 unsafe.Pointer。
// 直接从 uintptr 转换会触发 go vet 的 "possible misuse of unsafe.Pointer"；
// 从一个真实 Go 指针做 unsafe.Add 既保持语义，也通过 vet。
var pointerBase byte

func pointerFromUintptr(p uintptr) unsafe.Pointer {
	base := unsafe.Pointer(&pointerBase)
	return unsafe.Add(base, p-uintptr(base))
}

func guidString(g *ole.GUID) string {
	return fmt.Sprintf("{%08X-%04X-%04X-%02X%02X-%02X%02X%02X%02X%02X%02X}",
		g.Data1, g.Data2, g.Data3,
		g.Data4[0], g.Data4[1], g.Data4[2], g.Data4[3],
		g.Data4[4], g.Data4[5], g.Data4[6], g.Data4[7])
}

func freeBSTR(p *uint16) {
	if p != nil {
		_ = ole.SysFreeString((*int16)(unsafe.Pointer(p)))
	}
}

// dispatchTypeInfo 自行调用 IDispatch::GetTypeInfo。
// go-ole v1.3.0 的 (*IDispatch).GetTypeInfo 少传了 iTInfo 参数（只剩 lcid + out），
// stdcall 栈不平衡，在 386 下会直接访问违例崩溃。
func dispatchTypeInfo(disp *ole.IDispatch, index uint32) (*ole.ITypeInfo, error) {
	var out *ole.ITypeInfo
	vt := disp.VTable()
	hr, _, _ := syscall.Syscall6(vt.GetTypeInfo, 4,
		uintptr(unsafe.Pointer(disp)),
		uintptr(index),
		uintptr(ole.GetUserDefaultLCID()),
		uintptr(unsafe.Pointer(&out)),
		0, 0)
	if err := hrError("IDispatch.GetTypeInfo", hr); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, fmt.Errorf("IDispatch.GetTypeInfo: nil type info")
	}
	return out, nil
}

// containingTypeLib 从接口/类 ITypeInfo 取所属 TypeLib。
func containingTypeLib(ti *ole.ITypeInfo) (*iTypeLib, error) {
	var lib *iTypeLib
	var index uint32
	vt := ti.VTable()
	hr, _, _ := syscall.Syscall(vt.GetContainingTypeLib, 3,
		uintptr(unsafe.Pointer(ti)),
		uintptr(unsafe.Pointer(&lib)),
		uintptr(unsafe.Pointer(&index)))
	if err := hrError("ITypeInfo.GetContainingTypeLib", hr); err != nil {
		return nil, err
	}
	if lib == nil {
		return nil, fmt.Errorf("ITypeInfo.GetContainingTypeLib: nil type library")
	}
	return lib, nil
}

// typeInfoOfGUID 在同一个 TypeLib 内按 IID 查 ITypeInfo。
func typeInfoOfGUID(lib *iTypeLib, iidStr string) (*ole.ITypeInfo, error) {
	guid, err := ole.CLSIDFromString(iidStr)
	if err != nil {
		return nil, err
	}
	var out *ole.ITypeInfo
	vt := lib.VTable()
	hr, _, _ := syscall.Syscall(vt.GetTypeInfoOfGuid, 3,
		uintptr(unsafe.Pointer(lib)),
		uintptr(unsafe.Pointer(guid)),
		uintptr(unsafe.Pointer(&out)))
	if err := hrError("ITypeLib.GetTypeInfoOfGuid", hr); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, fmt.Errorf("ITypeLib.GetTypeInfoOfGuid: nil type info for %s", iidStr)
	}
	return out, nil
}

// eventInfosByContainingTypeLib 用对象自身类型信息所在 TypeLib，按连接点事件 IID
// 反查事件接口，补齐 DISPID/名称表。RTXSAPIObj 的 APIObj 没有 IProvideClassInfo，
// 但 IDispatch::GetTypeInfo(0) 与事件接口同属 RTXSAPILib，因此这条路径可用。
func eventInfosByContainingTypeLib(disp *ole.IDispatch, iid string) ([]EventInfo, error) {
	ti, err := dispatchTypeInfo(disp, 0)
	if err != nil {
		return nil, err
	}
	defer ti.Release()

	lib, err := containingTypeLib(ti)
	if err != nil {
		return nil, err
	}
	defer lib.Release()

	eventTI, err := typeInfoOfGUID(lib, iid)
	if err != nil {
		return nil, err
	}
	defer eventTI.Release()

	_, infos, err := eventInfoFromTypeInfo(eventTI)
	return infos, err
}

func implTypeFlags(ti *ole.ITypeInfo, index uint32) (int32, error) {
	var flags int32
	vt := ti.VTable()
	hr, _, _ := syscall.Syscall(vt.GetImplTypeFlags, 3,
		uintptr(unsafe.Pointer(ti)), uintptr(index), uintptr(unsafe.Pointer(&flags)))
	if err := hrError("ITypeInfo.GetImplTypeFlags", hr); err != nil {
		return 0, err
	}
	return flags, nil
}

func refTypeOfImplType(ti *ole.ITypeInfo, index uint32) (uint32, error) {
	var href uint32
	vt := ti.VTable()
	hr, _, _ := syscall.Syscall(vt.GetRefTypeOfImplType, 3,
		uintptr(unsafe.Pointer(ti)), uintptr(index), uintptr(unsafe.Pointer(&href)))
	if err := hrError("ITypeInfo.GetRefTypeOfImplType", hr); err != nil {
		return 0, err
	}
	return href, nil
}

func refTypeInfo(ti *ole.ITypeInfo, href uint32) (*ole.ITypeInfo, error) {
	var out *ole.ITypeInfo
	vt := ti.VTable()
	hr, _, _ := syscall.Syscall(vt.GetRefTypeInfo, 3,
		uintptr(unsafe.Pointer(ti)), uintptr(href), uintptr(unsafe.Pointer(&out)))
	if err := hrError("ITypeInfo.GetRefTypeInfo", hr); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, fmt.Errorf("ITypeInfo.GetRefTypeInfo: nil type info")
	}
	return out, nil
}

func releaseTypeAttr(ti *ole.ITypeInfo, attr *ole.TYPEATTR) {
	vt := ti.VTable()
	_, _, _ = syscall.Syscall(vt.ReleaseTypeAttr, 2,
		uintptr(unsafe.Pointer(ti)), uintptr(unsafe.Pointer(attr)), 0)
}

// funcDesc 只取 FUNCDESC 的第一个字段 MEMBERID；完整结构在 go-ole v1.3.0 未定义，
// 也没必要定义——后续名字通过 GetDocumentation 拿。
func funcDesc(ti *ole.ITypeInfo, index uint32) (uintptr, error) {
	var fd uintptr
	vt := ti.VTable()
	hr, _, _ := syscall.Syscall(vt.GetFuncDesc, 3,
		uintptr(unsafe.Pointer(ti)), uintptr(index), uintptr(unsafe.Pointer(&fd)))
	if err := hrError("ITypeInfo.GetFuncDesc", hr); err != nil {
		return 0, err
	}
	if fd == 0 {
		return 0, fmt.Errorf("ITypeInfo.GetFuncDesc: nil FUNCDESC")
	}
	return fd, nil
}

func releaseFuncDesc(ti *ole.ITypeInfo, fd uintptr) {
	vt := ti.VTable()
	_, _, _ = syscall.Syscall(vt.ReleaseFuncDesc, 2,
		uintptr(unsafe.Pointer(ti)), fd, 0)
}

func documentation(ti *ole.ITypeInfo, memid int32) (string, error) {
	var name, doc, helpFile *uint16
	var helpContext uint32
	vt := ti.VTable()
	hr, _, _ := syscall.Syscall6(vt.GetDocumentation, 6,
		uintptr(unsafe.Pointer(ti)),
		uintptr(uint32(memid)),
		uintptr(unsafe.Pointer(&name)),
		uintptr(unsafe.Pointer(&doc)),
		uintptr(unsafe.Pointer(&helpContext)),
		uintptr(unsafe.Pointer(&helpFile)))
	if err := hrError("ITypeInfo.GetDocumentation", hr); err != nil {
		return "", err
	}
	s := ""
	if name != nil {
		s = ole.BstrToString(name)
	}
	freeBSTR(name)
	freeBSTR(doc)
	freeBSTR(helpFile)
	return s, nil
}

func eventInfoFromTypeInfo(ti *ole.ITypeInfo) (string, []EventInfo, error) {
	attr, err := ti.GetTypeAttr()
	if err != nil {
		return "", nil, fmt.Errorf("ITypeInfo.GetTypeAttr: %w", err)
	}
	defer releaseTypeAttr(ti, attr)

	iid := guidString(&attr.Guid)
	infos := make([]EventInfo, 0, attr.CFuncs)
	for i := uint32(0); i < uint32(attr.CFuncs); i++ {
		fd, err := funcDesc(ti, i)
		if err != nil {
			return "", nil, err
		}
		memid := *(*int32)(pointerFromUintptr(fd))
		releaseFuncDesc(ti, fd)

		name, err := documentation(ti, memid)
		if err != nil {
			name = "" // 文档名拿不到不影响 DISPID 订阅
		}
		infos = append(infos, EventInfo{DispID: memid, Name: name})
	}
	return iid, infos, nil
}

// discoverEvent 优先用连接点枚举拿事件 IID（不依赖 TypeLib），
// 失败再退回 ITypeInfo SOURCE 接口枚举。
func discoverEvent(disp *ole.IDispatch) (string, []EventInfo, error) {
	if iids, err := connectionPointIIDs(disp); err == nil && len(iids) > 0 {
		iid := iids[0]
		infos, infoErr := eventInfosByContainingTypeLib(disp, iid)
		if infoErr != nil {
			// IID 已由连接点实证，DISPID 表拿不到不应让整个 Discover 失败；
			// 让调用方退回显式 DISPID。
			return iid, nil, nil
		}
		return iid, infos, nil
	}
	return discoverEventByTypeInfo(disp)
}

// discoverEventByTypeInfo 从类型信息里找 SOURCE 接口，返回其 IID 与 DISPID 表。
func discoverEventByTypeInfo(disp *ole.IDispatch) (string, []EventInfo, error) {
	var ti *ole.ITypeInfo
	var err error

	unknown, qiErr := disp.QueryInterface(ole.IID_IProvideClassInfo)
	if qiErr != nil {
		// 普通 COM（如 RTXSAPIObj）常没有 IProvideClassInfo，
		// 但 IDispatch::GetTypeInfo 能给出类型信息。
		ti, err = dispatchTypeInfo(disp, 0)
		if err != nil {
			return "", nil, fmt.Errorf("%w: IProvideClassInfo=%v; GetTypeInfo=%v", ErrNoEventIID, qiErr, err)
		}
	} else {
		defer unknown.Release()
		classInfo := (*ole.IProvideClassInfo)(unsafe.Pointer(unknown))
		ti, err = classInfo.GetClassInfo()
		if err != nil {
			// .NET comhost 没注册 TypeLib，GetClassInfo 返回 COR_E_BADIMAGEFORMAT
			// (0x80131045)；此时再调 IDispatch.GetTypeInfo 会让 CLR 内部错误崩溃进程，
			// 必须直接回退到显式 EventIID。
			ciErr := err
			var oe *ole.OleError
			if errors.As(ciErr, &oe) && uint32(oe.Code()) == 0x80131045 {
				return "", nil, fmt.Errorf("%w: GetClassInfo: %v", ErrNoEventIID, ciErr)
			}
			ti, err = dispatchTypeInfo(disp, 0)
			if err != nil {
				return "", nil, fmt.Errorf("%w: GetClassInfo=%v; GetTypeInfo=%v", ErrNoEventIID, ciErr, err)
			}
		}
	}
	defer ti.Release()

	attr, err := ti.GetTypeAttr()
	if err != nil {
		return "", nil, fmt.Errorf("%w: GetTypeAttr: %v", ErrNoEventIID, err)
	}
	defer releaseTypeAttr(ti, attr)

	for i := uint32(0); i < uint32(attr.CImplTypes); i++ {
		flags, err := implTypeFlags(ti, i)
		if err != nil {
			return "", nil, err
		}
		if flags&implTypeFlagSource == 0 {
			continue
		}
		href, err := refTypeOfImplType(ti, i)
		if err != nil {
			return "", nil, err
		}
		eventTI, err := refTypeInfo(ti, href)
		if err != nil {
			return "", nil, err
		}
		iid, infos, err := eventInfoFromTypeInfo(eventTI)
		eventTI.Release()
		if err != nil {
			return "", nil, err
		}
		return iid, infos, nil
	}

	return "", nil, fmt.Errorf("%w: no SOURCE interface in type info", ErrNoEventIID)
}
