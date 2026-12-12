# gpusurface reference demo

同一组 320×180 色条和三帧白色移动块，用于 Windows、Linux、macOS、Android、iOS 的显示检查。红色方向标记在左上角，蓝色在右下角。提供暂停/恢复、重建表面、提交状态，改变窗口比例时应保持居中黑边。

这是渲染测试，不是播放器或硬解性能测试。Windows/Apple/Android 在启动时由 CPU 生成并上传三个不可变原生图像，随后循环提交这些句柄；不覆盖 GPU 正在读取的图像。Linux demo 使用 CPU NV12 Picture 模式，每帧存在 CPU 拷贝和上传，界面明确标注，不作为 DMA-BUF 无 CPU 拷贝证明。

## 桌面运行

在本模块根目录执行：

```sh
go run ./examples/surfacedemo
```

| 平台 | 路径 | 环境 |
| --- | --- | --- |
| Windows | D3D11 BGRA8 → gpusurface DirectComposition，MyGo UI 在上方 | Windows amd64；运行时需要可用 D3D11 |
| macOS | BGRA IOSurface → Metal，独立视频视图 | macOS arm64/amd64；AppKit 主线程 |
| Linux | NV12 内存 → gpusurface Picture → MyGo Bitmap | amd64/arm64；MyGo v0.11.1 使用 GTK 3，需图形会话及 GTK 3/OpenGL |

Linux 显式 Picture 模式跳过 GTK 4 的原生窗口检测，避免 MyGo v0.11.1 的 GTK 3 与 GTK 4 同进程冲突。这条 demo 路径不验证原生 Wayland DMA-BUF 子表面。

## Android APK

需要 JDK、Android SDK、NDK 和可下载的 Gradle/Maven 依赖。使用与模块相同的 MyGo CLI 版本：

```sh
go install github.com/egoist/mygo/cmd/mygo@v0.11.1
export ANDROID_NDK_HOME=/path/to/android-ndk
cd examples/surfacedemo
mygo build -platform android/arm64 -debug
# x86_64 模拟器用 -platform android/amd64
```

APK 在 `build/android/` 下，具体文件名以 CLI 输出为准：

```sh
adb install -r build/android/<生成的文件名>.apk
adb shell monkey -p dev.gpusurface.demo 1
adb logcat | rg 'gpusurface|GoLog|AndroidRuntime'
```

最低 API 26，仅 arm64/x86_64。Kotlin 插件创建独立 SurfaceView，并在同一个原生容器上叠加半透明状态和按钮；Go 使用 purego 调用 JNI RegisterNatives 和 ANativeWindow_fromSurface，没有新增 C/JNI 桥接文件。手机系统库调用仍经 purego，MyGo 宿主及 purego 加载器自身的 cgo 依赖没有因此消失。

Surface 创建启动，销毁前同步停止和释放；窗口不可见时停止，可见时重建。旋转后核对比例与图像方向。Android `Present` 当前等待 GPU 完成，演示定时约 30 次/秒，不代表 60fps 性能基准。此版只验证 RGBA8，未使用 DriverYUV，也不声称验证硬解 YUV 色彩。

## iOS app

需要 macOS、Xcode 和 Apple SDK；真机需要开发签名。MyGo 宿主最低 iOS 17（gpusurface 后端自身为 iOS 13+），arm64 设备及 Apple Silicon 模拟器：

```sh
go install github.com/egoist/mygo/cmd/mygo@v0.11.1
cd examples/surfacedemo
mygo build -platform ios/simulator
# 真机在 mygo.json 的 ios.team 中配置开发团队，并配置合适签名：
mygo build -platform ios
```

Swift 插件提供独立 UIView 视频容器和半透明状态按钮。通过 purego 回调将 UIView 指针交给 Go，创建、停止和重建均在 UIKit 实际主线程；进入后台/移出窗口时停止，恢复时重建。视频经过 gpusurface 的 IOSurface/Metal 后端，Swift 不负责视频绘制。Swift/Kotlin 代码仅为移动应用宿主，不替代库的 purego 系统访问实现。

插件源由 `mygo-plugin.json` 自动打包，无需改 MyGo 的 internal 包或依赖源码。iOS 启用 cgo 是现有 MyGo/purego 运行时要求，不能关闭后声称已支持。

## 检查与判定

1. 红色标记始终在左上、蓝色在右下；白色块按三个位置循环，暂停后停住。
2. 调整窗口、分屏或旋转，图像不拉伸，黑边保持居中。
3. 半透明面板可以看见下方图像，按钮能响应；移动端面板由原生宿主绘制，桌面由 MyGo 绘制。
4. 重复重建、前后台/锁屏及旋转，恢复供帧，无 crash、失效句柄或持续增长的缓存。
5. 错误显示在面板，并在终端、logcat 或 Xcode console 输出。显示成功不等于硬解、YUV、HDR 或低延迟路径验收成功。

```sh
# 模块根目录；无图形会话时跳过已有 GTK 实机测试。
env -u DISPLAY -u WAYLAND_DISPLAY go test ./...
env -u DISPLAY -u WAYLAND_DISPLAY go test -race ./...
```

共用测试覆盖参考图方向、动画、边界、RGBA→BGRA、奇数尺寸 NV12 和参考色值、暂停/恢复与失败计数；Linux 新增显式 Picture 不访问 GTK 的回归测试。
