#!/usr/bin/env python3
"""HKLM 版注册（comhost 激活必须写 HKLM）。

用法：python register_hklm.py install|uninstall
注意：HKLM 写入通常需要管理员权限；x86 comhost 必须写 32 位注册表视图
（KEY_WOW64_32KEY），否则 386 客户端仍会报 0x80040154「没有注册类」。
"""
import os
import sys
import winreg

CLSID = "{A1B2C3D4-3333-3333-3333-000000000010}"
PROGID = "TestCOM.Interface.ConnectionPoint"
H = winreg.HKEY_LOCAL_MACHINE
R = "SOFTWARE\\Classes"
# x86 comhost.dll 必须由 32 位 COM 客户端加载；注册信息要写进 32 位注册表视图。
ACCESS = winreg.KEY_ALL_ACCESS | winreg.KEY_WOW64_32KEY
BIN = os.path.join(os.path.dirname(os.path.abspath(__file__)), "bin")
COMHOST = os.path.join(BIN, "TestCOMServer.comhost.dll")
CONFIG = os.path.join(BIN, "TestCOMServer.runtimeconfig.json")


def install():
    clsid_key = R + "\\CLSID\\" + CLSID
    inproc = clsid_key + "\\InprocServer32"

    k = winreg.CreateKeyEx(H, clsid_key, 0, ACCESS)
    winreg.SetValueEx(k, "", 0, winreg.REG_SZ, "COMTestConnectionPoint")
    winreg.CloseKey(k)

    k = winreg.CreateKeyEx(H, inproc, 0, ACCESS)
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

    k = winreg.CreateKeyEx(H, R + "\\" + PROGID, 0, ACCESS)
    winreg.SetValueEx(k, "", 0, winreg.REG_SZ, "COMTestConnectionPoint")
    winreg.CloseKey(k)

    k = winreg.CreateKeyEx(H, R + "\\" + PROGID + "\\CLSID", 0, ACCESS)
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
            winreg.DeleteKeyEx(H, p, ACCESS)
        except FileNotFoundError:
            pass
    print("HKLM 反注册完成")


if __name__ == "__main__":
    if len(sys.argv) != 2 or sys.argv[1] not in ("install", "uninstall"):
        print(__doc__)
        sys.exit(2)
    install() if sys.argv[1] == "install" else uninstall()
