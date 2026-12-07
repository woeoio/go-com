#!/usr/bin/env python3
"""注册 / 反注册 test-com-server 的 COMTestConnectionPoint（comhost 版）。

用法：
    python register.py install    # 注册（写 HKCU，无需管理员）
    python register.py uninstall  # 反注册

背景：go-ole 官方 test-com-server 的 master 是 .NET 9 comhost 版，
本机 .NET 8 SDK 编译（改 target 到 net8.0-windows），comhost 不导出
DllRegisterServer，所以要手动写注册表。这里用 Python（符合项目"脚本一律 Python"约定）。

注册项（HKCU\\Software\\Classes，等价于 HKCR 但无需管理员）：
  CLSID\\{A1B2C3D4-3333-3333-3333-000000000010}
    (Default) = COMTestConnectionPoint
    InprocServer32\\(Default) = <bin>/TestCOMServer.comhost.dll
    InprocServer32\\ThreadingModel = Both
    InprocServer32\\RuntimeVersion = v8.0
    InprocServer32\\Assembly = TestCOMServer
    InprocServer32\\Class = TestCOMServer.COMTestConnectionPoint
    InprocServer32\\ConfigFile = <bin>/TestCOMServer.runtimeconfig.json
  TestCOM.Interface.ConnectionPoint\\(Default) = COMTestConnectionPoint
  TestCOM.Interface.ConnectionPoint\\CLSID\\(Default) = {A1B2C3D4-3333-3333-3333-000000000010}
"""

import os
import sys
import winreg

CLSID = "{A1B2C3D4-3333-3333-3333-000000000010}"
PROGID = "TestCOM.Interface.ConnectionPoint"
CLASS_NAME = "TestCOMServer.COMTestConnectionPoint"
ASSEMBLY = "TestCOMServer"

HERE = os.path.dirname(os.path.abspath(__file__))
BIN = os.path.join(HERE, "bin")
COMHOST = os.path.join(BIN, "TestCOMServer.comhost.dll")
RUNTIMECONFIG = os.path.join(BIN, "TestCOMServer.runtimeconfig.json")

ROOT = winreg.HKEY_CURRENT_USER
BASE = r"Software\Classes"


def set_value(key, name, value):
    winreg.SetValueEx(key, name, 0, winreg.REG_SZ, value)


def install():
    for f in (COMHOST, RUNTIMECONFIG):
        if not os.path.exists(f):
            print(f"缺少文件: {f}")
            return 1

    # CLSID\CLSID
    clsid_key = winreg.CreateKey(ROOT, BASE + r"\CLSID\\" + CLSID)
    set_value(clsid_key, "", "COMTestConnectionPoint")

    inproc = winreg.CreateKey(clsid_key, "InprocServer32")
    set_value(inproc, "", COMHOST)
    set_value(inproc, "ThreadingModel", "Both")
    set_value(inproc, "RuntimeVersion", "v8.0")
    set_value(inproc, "Assembly", ASSEMBLY)
    set_value(inproc, "Class", CLASS_NAME)
    set_value(inproc, "ConfigFile", RUNTIMECONFIG)
    winreg.CloseKey(inproc)
    winreg.CloseKey(clsid_key)

    # ProgID
    progid_key = winreg.CreateKey(ROOT, BASE + "\\" + PROGID)
    set_value(progid_key, "", "COMTestConnectionPoint")
    clsid_sub = winreg.CreateKey(progid_key, "CLSID")
    set_value(clsid_sub, "", CLSID)
    winreg.CloseKey(clsid_sub)
    winreg.CloseKey(progid_key)

    print(f"已注册 {PROGID} -> {CLSID}")
    print(f"  InprocServer32 = {COMHOST}")
    return 0


def uninstall():
    for path in (
        BASE + "\\" + PROGID,
        BASE + r"\CLSID\\" + CLSID,
    ):
        try:
            winreg.DeleteKey(ROOT, path + r"\CLSID")
        except FileNotFoundError:
            pass
        try:
            winreg.DeleteKey(ROOT, path + r"\InprocServer32")
        except FileNotFoundError:
            pass
        try:
            winreg.DeleteKey(ROOT, path)
        except FileNotFoundError:
            pass
    print(f"已反注册 {PROGID}")
    return 0


if __name__ == "__main__":
    if len(sys.argv) != 2 or sys.argv[1] not in ("install", "uninstall"):
        print(__doc__)
        sys.exit(2)
    sys.exit(install() if sys.argv[1] == "install" else uninstall())
