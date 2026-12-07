# server（三期）

Go 编译 COM 服务器 DLL（对标 VB6 ActiveX DLL）。当前未实现。

技术路径：`-buildmode=c-shared` 导出 DllGetClassObject/DllRegisterServer + IClassFactory + STA 消息泵 + 自注册。
硬骨头：32 位 mingw-w64、DllMain 约束、STA 重入。spike 判据见 `D:/code/rtx/viim/ai/011` 第三章。

基座依赖 `../vtable`。
