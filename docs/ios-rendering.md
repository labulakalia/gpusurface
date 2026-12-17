# iOS GPU 视频显示

当前状态：首版后端代码和测试已加入；Linux 上的核心单元测试可以运行。Apple SDK 编译、Go 平台测试执行与真机渲染尚待验证，不能据此声明 iOS 已通过平台验收。

## 平台与输入

需要 iOS 13+、arm64（设备及 Apple Silicon 模拟器）、Metal 和 Apple SDK；不支持 amd64 模拟器。系统库统一通过 `github.com/ebitengine/purego v0.11.3` 调用，不使用 `import "C"`、C/Objective-C 源文件或桥接 ABI。

**构建限制：** purego v0.11.3 的 `is_ios.go` 明确拒绝 `CGO_ENABLED=0`，Go 工具链也要求 iOS 测试程序使用外部链接。因此当前宿主仍需 `CGO_ENABLED=1` 和 Apple 工具链来建立 Go/purego 的运行时；这不表示本库通过 cgo 访问系统 API。完全关闭 cgo 的 iOS 构建尚未支持，需要上游提供相应运行时支持，不能通过删除其构建保护来部署。

以 UIKit 提供的 UIView* 作为 `Options.Window` 创建独立视频视图。`Composite: true` 将视频视图放在容器子视图的最下方，UI 需要自行配置透明；视频视图不接收触摸。`Composite: false` 将其追加在容器内容上方。库不修改宿主已有 UI 的透明度。

输入接口：

| 接口 | 原生输入 | 首版格式 |
| --- | --- | --- |
| `Present(handle)` | IOSurfaceRef，与 macOS 的调用方式相同 | BGRA8、NV12 420v / 420f；YUV 默认 BT.709 |
| `PresentPixelBuffer(handle)` | CVPixelBufferRef，推荐用于 VideoToolbox 输出 | BGRA8、NV12 视频/全范围；识别 BT.601 / BT.709 矩阵附件，缺失时默认 BT.709 |

输入必须由生产者保证有效、内容就绪，并能通过 IOSurface 与 Metal 共享；不支持的格式或无法导入的图像返回 `ErrFormat`，不下载到 CPU 再上传。未知 YUV 矩阵以及已标记 PQ/HLG 的 CVPixelBuffer 返回 `ErrUnsupported`。首版不支持 P010、10 位输出或 HDR；`HDR10`、`Drawable10Bit`、`Adapter`、`Picture`、`AboveWindow` 选项会返回 `ErrUnsupported`。

Metal 使用线性采样绘制视频，沿用 `FitRect` 的保持宽高比、居中和黑边计算。每次呈现会清为不透明黑色；没有新帧时保留最后显示的内容，直到系统重新创建显示目标。

## 宿主与线程

`New`、`Resize`、`Attach`、`Detach`、`Close` 必须从 UIKit 主线程调用。调用方应通过原生宿主的主线程执行入口调用 Go；任意 goroutine 调用 `runtime.LockOSThread` 并不会把它变成 UIKit 主线程。返回 error 的方法会拒绝线程错误，`Detach` / `Close` 因没有 error 返回值而对线程误用 panic。

`Present` / `PresentPixelBuffer` 可从工作 goroutine 调用，提交之间串行。工作线程等待 `nextDrawable` 时不占用 UIKit 生命周期锁。等待期间布局、尺寸或容器发生变化时，旧提交返回 `ErrNotReady`，由调用方按新目标重试。不要同时在其他线程操作借出的 Metal command queue 或相关资源而绕过生产者同步契约。

宿主示意（`hostUIView` 必须是宿主提供的真实原生 UIView*）：

```go
// 在 UIKit 主线程执行。
video, err := gpusurface.New(gpusurface.Options{
    Window: hostUIView,
    Composite: true,
    Timings: 120,
})
// 处理 err；生产者取得已解码且内容就绪的 CVPixelBufferRef 后：
err = video.PresentPixelBuffer(pixelBuffer)
// err == nil 表示提交成功，不表示 GPU 已完成或已显示。
```

宿主负责向容器提供视频所在区域以及透明 UI 层级，不能将 MyGo 的窗口 ID 或 UI renderer 的 CAMetalLayer* 当成 UIView*。现有 `github.com/egoist/mygo v0.11.1` 的移动宿主需要通过公开原生桥接提供这个容器；本次不修改 MyGo 的 Swift 宿主或声称直接调用其 `Window.NativeHandle()` 就可以完成集成。

## 所有权、同步与背压

调用方在整个提交调用期间必须持有输入的有效引用。成功提交后可以释放自己的引用：purego 注册的 Metal 完成回调持有对应 CVPixelBuffer，以及纹理视图和底层 IOSurface，直到 GPU 不再读取。失败的帧没有转移生产者的所有权，调用方仍可释放或重试。

持有对象引用不等于禁止任意代码覆写像素。生产者不能在 GPU 完成前修改或手动复用同一块存储。正常 CVPixelBufferPool 应尊重引用计数；自行管理的 IOSurface 池必须自行实现完成/复用同步。`Device()` 和 `Queue()` 返回借用的 MTLDevice*、MTLCommandQueue*，在 Close 前有效，不能由调用方 release。使用同一 command queue 的生产者应先提交写入，再调用 Present，随后才在该 queue 中提交覆盖输入的工作；跨队列输入需要生产者完成就绪同步。

纹理缓存最多保留 8 个底层 IOSurface 的封装；缓存按保留的 IOSurface 身份匹配，避免原始输入指针回收后误命中。缓存创建独立的 CVPixelBuffer 别名用于纹理导入，不永久保留生产者的 CVPixelBuffer，避免耗尽解码帧池。缓存与在途提交各自持有 Go 引用计数租约，缓存淘汰与 Close 不会提前释放仍被 GPU 完成回调持有的输入或纹理。Objective-C 对象不保存 Go 指针；purego 管理 block 闭包，提交后释放本地 block 引用，Metal 在 GPU 完成后释放其副本。

最多允许 3 个 GPU command buffer 在途；达到上限返回 `ErrBusy`，不增加播放队列。`nextDrawable` 仍受系统 drawable 供应约束，允许系统超时，失败时返回 `ErrNotReady`；iOS 不承诺 macOS 的关闭显示同步行为。提交后的 GPU 错误会在后续提交时报告，调用方应 Close 并重建后端。

## 尺寸与生命周期

- `Size()` 返回物理像素尺寸，`Scale()` 返回当前屏幕 pixels/point。
- 视频 UIView 随容器的 bounds 自动布局，UIKit 布局按当前 screen scale 更新 drawable 尺寸。`Resize(w, h)` 可显式设置物理像素尺寸，下一次 UIKit 布局会重新按 bounds × scale 更新。
- 进入后台、场景失活、视图没有 window 或零尺寸时，提交返回 `ErrNotReady`。恢复后可继续提交。
- `Detach()` 移除视频视图并保留 Metal 资源；`Attach(newUIView)` 可重新附着或迁移到另一容器。
- `Close()` 幂等，移除视频视图并释放库持有的资源，不等待显示反馈或在主线程等待 GPU。已经提交的工作由purego 注册的 Metal 完成回调保留所需资源。
- Close 后提交、Resize、Attach 返回 `ErrClosed`，`Size()` 为 0×0，`Device()` / `Queue()` 为 0。

`Timings()` 仍在 Close 后读取。首版记录成功提交的 Submitted / Encoded，尚未接入真实屏幕呈现时间，Presented 始终为 0；不能用它估算完整显示延迟。iOS 的 `SetDirect` / `SetOverlayAtlas` 返回 `ErrUnsupported`，`Direct` 为 false；`SetOverlay` 与当前非 macOS 后端相同为空操作，UI 由宿主合成。

## 验证入口

通用核心与桌面回归：

```sh
go test ./...
go test -race -run '^TestIOS' .
```

没有图形会话时，可以清除 DISPLAY / WAYLAND_DISPLAY 后运行，已有 GTK 实机测试会跳过。核心测试覆盖颜色矩阵和范围、奇数尺寸平面校验、比例缩放、边界与失败输入、生命周期、背压/原生错误传播、计时容量和并发关闭。

在安装 Xcode 的 macOS 上编译设备与模拟器后端：

```sh
./scripts/check-ios.sh
```

此脚本只验证构建，不启动设备。Go 平台测试位于 `native_ios_test.go`，通过 purego 验证真实 Core Video 元数据、颜色附件、BGRA/NV12 纹理导入、缓存复用与淘汰、CPU 输入拒绝、单缓冲区解码池的释放以及 UIKit 生命周期。使用支持运行 Go iOS 测试的设备/模拟器宿主执行；UIView 测试要求宿主在 UIKit 主线程执行，否则明确跳过。需要 Metal；编译成功和模拟器结果均不等同于设备验收。

跨平台的 `ios_resources_test.go` 直接覆盖引用租约、GPU 读取期间淘汰/关闭、失败释放、并发完成、三帧上限和 GPU 错误锁存；无需 Apple SDK。Linux 可检查 Go 源码和平台测试的类型，但依赖要求及缺少 Apple SDK 会阻止完整 iOS 构建，不计为 iOS 构建通过。

真机仍需验证：VideoToolbox 连续输出、1080p60 基线、透明 UI 与触摸、旋转/分屏、前后台/锁屏、Detach/Attach、长时间内存与功耗、GPU 处理中 Close、无 CPU 像素回读，以及缓存不阻塞真实解码帧池。
