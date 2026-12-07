#!/usr/bin/env python3
"""HKLM 版注册（comhost 激活必须写 HKLM）。

用法：python register_hklm.py install|uninstall
注意：HKLM 写入通常需要管理员权限；本环境沙箱允许时可直接执行。
"""
import os
import sys
import winreg

CLSID = "{A1B2C3D4-3333-3333-3333-000000000010}"
PROGID = "TestCOM.Interface.ConnectionPoint"
H = winreg.HKEY_LOCAL_MACHINE
R = "SOFTWARE\\Classes"
BIN = os.path.join(os.path.dirname(os.path.abspath(__file__)), "bin")
COMHOST = os.path.join(BIN, "TestCOMServer.comhost.dll")
CONFIG = os.path.join(BIN, "TestCOMServer.runtimeconfig.json")


def install():
    clsid_key = R + "\\CLSID\\" + CLSID
    inproc = clsid_key + "\\InprocServer32"

    k = winreg.CreateKey(H, clsid_key)
    winreg.SetValueEx(k, "", 0, winreg.REG_SZ, "COMTestConnectionPoint")
    winreg.CloseKey(k)

    k = winreg.CreateKey(H, inproc)
    for n, v in [
        ("", COMHOST),
        ("ThreadingModel", "Both"),
        ("RuntimeVersion", "v8.0"),
        ("Assembly", "TestCOMServer"),
        ("Class", "TestCOMServer.COMTestConnectionPoint"),
        ("ConfigFile", CONFIG),
    ]:
        winreg.SetValueEx(k, n, 0, winreg.REG_SZ, v)
    winreg.CloseKey(k)

    k = winreg.CreateKey(H, R + "\\" + PROGID)
    winreg.SetValueEx(k, "", 0, winreg.REG_SZ, "COMTestConnectionPoint")
    winreg.CloseKey(k)

    k = winreg.CreateKey(H, R + "\\" + PROGID + "\\CLSID")
    winreg.SetValueEx(k, "", 0, winreg.REG_SZ, CLSID)
    winreg.CloseKey(k)

    print("HKLM 注册完成:", PROGID, "->", CLSID)


def uninstall():
    for p in [
        R + "\\" + PROGID + "\\CLSID",
        R + "\\" + PROGID,
        R + "\\CLSID\\" + CLSID + "\\InprocServer32",
        R + "\\CLSID\\" + CLSID,
    ]:
        try:
            winreg.DeleteKey(H, p)
        except FileNotFoundError:
            pass
    print("HKLM 反注册完成")


if __name__ == "__main__":
    if len(sys.argv) != 2 or sys.argv[1] not in ("install", "uninstall"):
        print(__doc__)
        sys.exit(2)
    install() if sys.argv[1] == "install" else uninstall()
