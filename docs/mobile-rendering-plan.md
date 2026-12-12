# gpusurface iOS / Android 渲染支持开发规划

日期：2026-12-12。状态：iOS 首版代码与核心测试已加入，Apple SDK 编译和真机验收待完成；Android 首版 EGL/GLES 与同步回收路径已加入，NDK 构建及平台验收见专项文档。当前范围：对齐桌面 GPU 帧显示行为，暂不考虑 libmpv 渲染与播放接入。

## 1. 目标与范围

将当前桌面端的“接收已有 GPU 视频帧，在原生视频表面上渲染，由系统合成器与 UI 合成”方式扩展到 iOS 和 Android。保持 Windows、macOS、Linux 现有调用方式可用。

首版目标：

- iOS：CVPixelBuffer / IOSurface 支撑的视频帧，通过 Metal 渲染至 UIView 内的 CAMetalLayer。
- Android：接收生产者提供的 AHardwareBuffer，通过 EGLImage / OpenGL ES 导入并渲染至独立的视频 ANativeWindow；SurfaceTexture 作为后续可选输入扩展。
- 视频像素默认不下载到 CPU；能力不足时返回明确错误，不静默切换 CPU 路径。
- 对齐桌面的画面缩放、保持宽高比、居中黑边、窗口尺寸变化、独立视频层与透明 UI 合成，并处理移动端生命周期。任意画面旋转、镜像和通用裁剪接口作为后续增强。
- 首版验证 SDR、8 位硬解显示；10 位、HDR、额外 GPU 后端分别按能力和实机结果开放。

gpusurface 负责显示，不负责解封装、解码、音频播放或音视频主时钟。VideoToolbox、MediaCodec 等由外部生产者管理；生产者在输入就绪且需要显示时提交 GPU 帧，gpusurface 尽快编码并交给系统呈现，不新增播放器调度或按 PTS 等待的队列。libmpv 的渲染接口、资源桥接、播放示例及其验收均不纳入本轮规划。

当前实现、宿主接口、支持范围和验证入口见 [iOS GPU 视频显示](ios-rendering.md) 与 [Android GPU 视频显示](android-rendering.md)。本文保留完整开发目标，已加入代码不代表全部阶段或平台验收已完成。

## 2. 当前代码与复用边界

| 现状 | 相关代码 | 移动端影响 |
| --- | --- | --- |
| 公共入口为 Options、New、Present(uintptr)、Resize、Close | `../gpusurface.go` | 保留桌面兼容；移动端增加明确的帧类型和宿主绑定契约 |
| macOS 使用 Metal / IOSurface，包含 AppKit 窗口与图层管理 | `../gpusurface_darwin.go` | 可抽取着色器、平面采样和渲染逻辑；NSWindow / NSView 部分不能直接用于 UIKit |
| macOS 有 10 位、HDR、overlay 和 direct 模式实现 | `../hdr_darwin.go`、`../overlay_darwin.go`、`../direct_darwin.go` | 按能力复用；不将桌面 direct 模式套用到移动端 |
| Linux 接收 DMABuf，走 Wayland 或 Picture | `../gpusurface_linux.go` | Android 不继承 Wayland、GTK 或 Linux DMABuf ABI |
| iOS 已有 purego / UIKit / Metal；Android 已有 purego / EGL / GLES 首版 | `../gpusurface_ios.go`、`../gpusurface_android.go`、`../direct_stub.go` | 两端系统 API 全部经 purego；当前 purego 的 iOS 运行时与 Android 加载器仍要求 CGO_ENABLED=1，完全关闭 cgo 待上游支持 |

仓库模块依赖 `github.com/egoist/mygo v0.11.1`。同工作区 `planck/third_party/mygo` 中可见 Swift / Kotlin 移动宿主及 Android EGL 渲染代码，仅作为接口调查线索；不能据此认定当前模块使用的 MyGo 版本具有完全相同的公开接口。M0 必须对实际解析的依赖版本和发布方式进行确认。

## 3. 平台方案

### 3.1 iOS：Core Video → Metal → CAMetalLayer

```text
VideoToolbox / 其他原生帧生产方
  → CVPixelBuffer（符合 Metal 兼容条件）
  → CVMetalTextureCache（按平面创建纹理视图）
  → Metal：YUV 转 RGB、缩放、居中黑边
  → CAMetalLayer drawable
  → Core Animation 合成视频与 MyGo UI
```

以 CVPixelBuffer 为首选输入，保留其平面布局、色彩附件和原生引用；以 CVMetalTextureCacheCreateTextureFromImage 导入。IOSurface 输入作为补充入口，逐项验证来源、布局及 Metal 兼容性，不假设任意 IOSurface 均可采样。首版支持 BGRA8、NV12；区分 NV12 全范围和视频范围，至少实现 BT.601 / BT.709 的显式选择。

创建独立 UIView，其 backing layer 为 CAMetalLayer，插入宿主指定的容器。视频和 MyGo 各自管理自己的绘制目标。宿主负责透明 UI、层级、裁剪、布局和触摸传递；若 MyGo 当前不支持此组合，先补公开宿主接口再集成。需要统一离屏特效时，再设计同一渲染管线内的纹理合成接口。

UIKit 视图创建、布局、附着和移除在主线程执行。渲染提交由单一渲染执行器管理；进入后台后停止取 drawable 和提交新的 GPU 工作。由帧生产者保证输入就绪，消费者将 CVPixelBuffer、CVMetalTexture 和命令相关引用保持至 GPU 完成；实际呈现回调不作为唯一资源回收条件。

按 points × contentScale 更新 drawable 像素尺寸，处理旋转、分屏、安全区和零尺寸。模拟器仅验证构建与部分行为，硬解、功耗、HDR 和真实呈现必须在设备验证。最小 iOS 版本在 M0 根据依赖及 SDK 确定并固定。

### 3.2 Android：AHardwareBuffer → EGLImage → OpenGL ES

```text
外部 GPU 帧生产者（管理解码或其他图像来源）
  → AHardwareBuffer + 输入就绪同步 + 缓冲区租约
  → EGLClientBuffer / EGLImage
  → OpenGL ES：纹理采样、缩放、居中黑边
  → EGLSurface（独立的视频 ANativeWindow）
  → 系统合成器 + MyGo UI
```

以 AHardwareBuffer 为首版 GPU 帧入口，对齐桌面 Present 接收已有原生 GPU 图像的方式。通过 EGLClientBuffer / EGLImage 导入，按格式、usage、扩展和驱动实际能力选择纹理目标。Android API 26+ 作为该入口的最低 API 基线，M0 再与 MyGo / NDK 对齐。来自 AImageReader 的帧必须连同 AImage、acquire fence 及归还协议管理，不能只 acquire AHardwareBuffer 后就提前归还上游可复用的图像。

最终显示目标由宿主提供独立的 SurfaceView / ANativeWindow；不得与 MyGo 同时作为同一个 BufferQueue 的 EGL 生产者。UI 层级、透明度、裁剪和输入由宿主明确管理并验证。gpusurface 不创建、不配置也不驱动 MediaCodec。

首版选择 EGL / OpenGL ES，不以前置实现 Vulkan 为条件。先验证 RGBA 导入，再验证目标设备上硬解 YUV 缓冲区的外部纹理采样；查询所需 EGL/GL 扩展，验证 shader 版本、颜色范围和驱动转换行为。外部 YUV 纹理由驱动采样转换时，不再重复应用 NV12 转换矩阵；不能将其虚构成 CPU 可见的连续 NV12 平面。不假设任意解码器都能提供可导入的 AHardwareBuffer，不兼容时明确返回错误。

SurfaceTexture 可在首版 GPU 帧接口完成后作为可选输入扩展：外部生产者管理解码器和输出 Surface，适配器在拥有 EGL context 的线程更新 GL_TEXTURE_EXTERNAL_OES 并提交显示。解码输出 Surface 与最终显示 Surface 是两个不同对象，不能复用同一 BufferQueue。此扩展不作为首版完成条件。

P010 / 10 位导入需单独能力检测，不承诺所有设备均支持。受保护内容、DRM、安全 Surface 不在首版范围。未来 Vulkan 外部内存后端独立立项。

Android 首版实现差异：GPU 读取通过 glFinish 同步完成，每次最多一个提交执行；尚未实现三帧异步在途与 release fence。Acquire fence 使用借用 fd 和零超时 poll。仅显式启用 DriverYUV 后接受驱动颜色转换，不承诺通用矩阵/范围选择；必须经过设备色彩验证。生命周期由宿主通过 Detach/Attach 通知。上述后续优化与完整验收目标不作为已完成能力。

### 3.3 无 CPU 像素拷贝的定义

CPU 可以传递句柄、处理回调、提交 GPU 命令和管理 fence；正常 GPU 路径禁止为显示而使用 glReadPixels、AHardwareBuffer_lock、CVPixelBufferLockBaseAddress 或逐帧 CPU YUV/RGB 转换。测试中用于生成参考图、读取校验结果的操作须独立标记，不能混入性能结论。

纹理导入不等于绝对零开销。YUV 转换、绘制到目标和系统合成可能包含 GPU 工作或 GPU 拷贝；文档与指标分别报告 CPU 像素拷贝、GPU 拷贝和 GPU 渲染，不统称“完全零拷贝”。

## 4. API 与资源契约

以下是拟议接口职责，名称与签名在 M0 冻结；本文不将尚未实现的 API 作为现有能力。

| 职责 | 拟议设计 |
| --- | --- |
| 创建目标 | 移动端专用构造入口，接收 UIKit 容器或 Android 显示目标；不改变现有 Options.Window 的桌面语义 |
| iOS 帧输入 | 平台类型包装 CVPixelBuffer / IOSurface，携带可见区域、时间戳和色彩信息 |
| Android 帧输入 | 首版提供 AHardwareBuffer 帧入口；SurfaceTexture 后续可选，不让 Present(uintptr) 隐式猜测句柄类型 |
| 设备互操作 | 按需暴露受约束的 Metal 设备 / EGL 执行入口，明确所有权、有效期及线程；不得任意并发操作内部 context |
| 能力查询 | 报告输入类型、格式、颜色范围、10 位 / HDR、overlay、同步与时间反馈能力；不支持项返回明确原因 |
| 生命周期 | 显式 Attach / Detach 或等价接口，区分暂时无显示目标与永久 Close |
| 帧完成 | 明确“提交成功”“GPU 读取完成可回收”“实际显示”三种事件；可回收不等于已显示 |

首版帧描述提供尺寸、格式、必要的平面与色彩信息、输入同步和 tag；保留生产者时间戳及其时钟域用于观测，不用于内部播放调度。通用旋转、镜像、裁剪及完整 HDR 元数据接口后续扩展。无法提供真实显示时间时，Presented 保持 0，不用 GPU 完成时间或提交时间伪装。

所有权规则：

1. 提交失败时生产者继续拥有输入；适配器回滚临时引用和已取得的内部资源。
2. 提交成功时，消费者持有足够的原生引用或租约直至 GPU 不再访问。对象引用与允许生产者覆写缓冲区是两个独立条件。
3. 成功接管的帧，无论正常完成、队列丢弃、Detach、错误还是 Close，均恰好归还一次。闭包句柄通过受管理注册表跨原生回调传递，不让 C 保存 Go 指针。
4. Android 原生 fence fd 在 API 中明确是借用还是转移；以 -1 表示无 fence，fd 0 仍有效。失败分支、超时和取消不得泄漏 fd。
5. 同一渲染执行器串行调用 Present / Resize / Detach；跨线程操作通过任务队列，Close 不能在持锁等待中阻塞完成回调所需的执行器。

仅保留有限的 GPU 在途资源，暂定上限 3 帧，按平台限制和内存预算进一步缩减；达到上限时采用可判定的背压或丢弃尚未提交的旧帧，具体策略在 M0 固定。不设置按 PTS 等待的播放队列，不回收 GPU 正在读取的帧。使用 generation 区分目标重建前后的任务及回调。

状态约定：Created → Attached → Suspended/Detached → Attached → Closed。无目标或后台暂停时拒绝新帧并返回可判定的暂不可呈现状态，避免无限等待；Close 幂等，Closed 不可重新 Attach。上下文丢失后清理旧 GL 对象及导入缓存，重建后仅接受新 generation 的资源。

## 5. 与当前桌面行为的对应关系

以现有桌面后端的共同显示行为为首版基准，平台专属功能按能力显式声明。相同的是输入就绪后提交 GPU 帧、独立视频层合成及资源管理；不同平台无需使用相同原生句柄或图形 API。

| 桌面行为 | iOS 对应实现 | Android 对应实现 |
| --- | --- | --- |
| New 创建并绑定原生视频目标 | UIKit 容器 + CAMetalLayer | 独立 ANativeWindow + EGLSurface |
| Present 接收已有原生 GPU 帧 | CVPixelBuffer / 兼容 IOSurface → Metal 纹理 | AHardwareBuffer → EGLImage / GL 纹理 |
| 输入就绪后尽快编码和提交 | Metal command buffer 提交及 drawable 呈现 | EGL/GL 提交及 swap；具体显示节奏由系统控制 |
| FitRect 保持宽高比、居中、黑边 | 复用比例计算，在 Metal 渲染目标上清黑 | 复用比例计算，在 GL 渲染目标上清黑 |
| Resize / Size / Scale | drawable 像素尺寸与 UIKit points / scale | EGLSurface 像素尺寸与宿主密度信息 |
| Composite 视频在 UI 下方 | 视频 UIView 在透明 MyGo UI 下方 | 独立视频 Surface 在透明 MyGo UI 下方 |
| 重用帧池的纹理封装 | 有界纹理缓存，防止句柄复用误命中 | 有界 EGLImage/纹理缓存，结合租约与 generation |
| Close 释放原生资源 | 完成 GPU 访问后释放引用、移除图层 | 完成 GPU 访问后释放纹理、EGL 和窗口引用 |
| Timings 区分提交与实际显示 | 使用可取得的 Metal 时间反馈，缺失值为 0 | 使用实际支持的呈现反馈，缺失值为 0 |

首版必须验证创建、GPU 帧提交、比例缩放、Resize、UI 合成、有限资源复用和 Close；移动端额外验证前后台与原生目标重建。保持现有桌面 API 和行为兼容，移动专用输入使用明确契约。

桌面 macOS 的 direct 模式、HDR 和内部 overlay 不是所有桌面后端的共同能力，不作为移动端首版的隐含承诺。移动端缺失的能力明确报告，不静默伪装为已实现；系统合成也不保证沿用 macOS 的关闭显示同步策略。

## 6. 代码组织与依赖

- 抽取 Apple 共用的着色器、格式映射、宽高比计算和有限资源队列；AppKit / UIKit 宿主分别实现，避免把整个 macOS 文件放宽构建约束。
- 增加 `gpusurface_ios.go`、`gpusurface_android.go` 及平台桥接文件，相关 `_test.go` 与平台能力说明。文件名仅为建议，以接口冻结结果为准。
- Android 独立管理 EGL context、EGLImage、AHardwareBuffer 和 ANativeWindow 引用；系统访问统一 purego，不新增 cgo/C/JNI 桥接。本次输入为原生句柄，不管理 JavaVM 或 JNI 引用；后续可选 Java/SurfaceTexture 扩展不得持久化线程局部 JNIEnv。purego v0.11.3 的 Android 动态加载器内部仍依赖 cgo，构建限制与本库系统调用方式分别记录。
- iOS 使用 purego 动态加载公开 UIKit / Metal / Core Video / IOSurface API，沿用 darwin 的系统访问方式；禁止新增 cgo、C/Objective-C 桥接或通过 cgo 调用系统 API。当前 purego v0.11.3 的 iOS 运行时仍要求构建时启用 CGO_ENABLED=1；这项上游限制与本库的纯 Go 系统调用实现分别记录，完全关闭 cgo 不作为已实现能力。
- 跨平台 Go 核心测试与 purego 原生平台测试分离；移动宿主的 Swift/Kotlin、NDK、Apple SDK 构建分别有可复现入口。
- MyGo 的宿主变更由公开接口承载；实现时单列依赖仓库变更与版本更新，不绕过 Go internal 包限制。

## 7. 实施阶段与交付门槛

阶段按依赖推进，不预先承诺未验证驱动上的完成日期。

| 阶段 | 工作与交付物 | 通过条件 |
| --- | --- | --- |
| M0：接口与环境验证 | 固定 MyGo/SDK/NDK 版本，选择最低 OS；验证宿主容器、双表面 UI 层级、桥接构建；完成帧与所有权接口评审 | 两平台各有原生目标与测试图呈现原型；资源和线程契约明确；记录尚未通过项 |
| M1：可测试核心 | 有限在途资源、状态机、格式与尺寸校验、比例缩放、完成与归还协议 | 正常、边界、失败单元测试及并发测试通过 |
| M2：iOS SDR | CVPixelBuffer 导入、Metal 渲染、UIView 合成、生命周期 | 真机硬解 BGRA/NV12 画面与 UI 正常；后台恢复、旋转、释放验证通过 |
| M3：Android SDR | AHardwareBuffer 导入、EGL/GLES、独立显示目标、宿主合成 | 外部生产者的 GPU 视频帧与 UI 正常；surface 重建与 context lost 恢复通过 |
| M4：外部资源与性能 | 输入格式与生产者兼容性、能力查询、资源统计、桌面行为回归、长时测试 | 指定设备的格式、fence、引用和无 CPU 像素回读证据完整；不支持设备有明确错误 |
| M5：后续增强 | 按需增加 SurfaceTexture 输入、通用旋转/镜像/裁剪、P010/10 位、HDR、overlay；另行评估 Android Vulkan | 独立评审与实机验收后开放能力位，不阻塞首版 |

M2 和 M3 可在 M1 接口稳定后并行。AHardwareBuffer 导入是 Android 首版的核心路径，应在 M0 完成可行性验证，不后移为可选任务。首版发布门槛为 M0–M4 中声明支持的路径通过，并逐项满足第 5 节的桌面行为对应要求；M5 不阻塞首版。

## 8. 测试与验收

每个新功能提交前必须包含核心逻辑、正常场景、边界和失败场景的单元测试；仅交付本文不代表这些功能或测试已经实现。

| 测试层 | 必测内容 |
| --- | --- |
| 纯逻辑单元测试 | 奇数尺寸及色度平面计算、无效句柄、零尺寸、乘法溢出、FitRect 比例与黑边、颜色范围与矩阵选择、能力拒绝 |
| 队列与所有权 | 队列满/丢帧、提交失败回滚、同一缓冲区重用、完成回调乱序、恰好归还一次、Close 幂等、过期 generation、fence fd 0/-1、取消及超时 |
| 原生故障注入 | 导入失败、shader/纹理创建失败、无 drawable、EGL_BAD_SURFACE、EGL_CONTEXT_LOST、JNI 异常、中途后台/销毁 |
| 渲染正确性 | 已知色块、601/709 与全/视频范围、透明叠加、纹理坐标方向、非整倍数尺寸、比例缩放、黑边、窗口布局变化；校验读回仅在测试使用 |
| 移动生命周期 | 旋转与多窗口、反复 Attach/Detach、前后台、锁屏、Android Surface 销毁重建、iOS 暂无 drawable、渲染中关闭 |
| 外部生产者集成 | 原生硬解生产者提交 GPU 帧；分辨率/格式切换、停止供帧后保持最后画面、恢复供帧、帧池重复使用、不兼容输入明确报错；测试不实现播放器 |
| 桌面回归 | Linux 单元测试；Windows/macOS 构建及平台测试；现有 Present/Resize/Close 行为兼容 |

性能与设备记录要求：

- 首轮基线使用 H.264 1080p60 SDR；HEVC、4K、10 位各自独立标注硬件支持。iOS 至少两代真机，Android 至少覆盖 Adreno 与 Mali，其他 GPU 在有设备证据后加入矩阵。
- 每次结果记录设备、GPU、OS、驱动/图形扩展、SDK/NDK、MyGo 版本、外部生产者及解码器、输入格式、显示刷新率、分辨率和热状态。
- 记录提交及 GPU 完成耗时的 P50/P95/P99、可获得的真实呈现时间、丢帧、队列深度、资源数量、内存、CPU 与功耗趋势；不可取得的指标明确留空。
- 30 分钟播放及至少 100 次前后台/目标重建循环后，原生对象、fd、JNI 引用和缓存计数应回到稳定基线；持续队列深度不超过配置上限。
- 通过 Instruments / GPU capture、Android 图形跟踪与代码审查验证正常显示链路没有 CPU 像素回读。CPU 占用低不能单独证明零 CPU 拷贝。
- 稳定非热降频条件下，目标样本提交工作应满足 60 Hz 帧预算；分别报告解码、渲染和系统呈现造成的丢帧，不承诺所有设备均支持 4K60。

CI 中执行纯逻辑测试、竞态检查及桌面构建检查；iOS 编译使用 macOS runner 和 Apple SDK，Android 使用固定 NDK 工具链。模拟器/模拟环境结果与真机报告分开，不以交叉编译通过替代硬解和渲染验收。

## 9. 主要风险与处理

| 风险 | 处理 |
| --- | --- |
| MyGo 实际版本没有所需宿主接口或透明合成行为 | M0 先验证并形成独立依赖变更，未完成时不承诺 UI 叠加 |
| Android 厂商的外部纹理、颜色与 AHardwareBuffer 能力不同 | 运行时探测加实机白名单式证据；格式不兼容时拒绝导入，不默默 CPU 回退 |
| 只有缓冲区引用，没有完整生产者/消费者同步 | 以租约、fence 和 GPU 完成事件组成完整协议，专测过早复用 |
| 后台仍执行 GPU 工作、旧回调写入新目标 | 状态机、串行执行器、generation 隔离以及有界清理 |
| 将显示后端扩展为解码器或播放器 | 外部生产者管理解码与调度，后端仅接收 GPU 帧并尽快提交；对照第 5 节验收 |
| 10 位输入被当成完整 HDR | 将输入精度、转换、输出格式、色彩空间及显示能力逐项查询和验证 |

## 10. 官方参考

以下资料用于平台方案设计，具体版本与可用性在 M0 固定；链接于 2026-12-12 核对。

- [Apple：CAMetalLayer](https://developer.apple.com/documentation/quartzcore/cametallayer) 与 [自定义 Metal view](https://developer.apple.com/documentation/metal/creating-a-custom-metal-view)。
- [Apple：CVMetalTextureCache](https://developer.apple.com/documentation/corevideo/cvmetaltexturecache-q3j)。
- [Android NDK：AHardwareBuffer](https://developer.android.com/ndk/reference/group/a-hardware-buffer)。
- [Android：SurfaceTexture](https://developer.android.com/reference/android/graphics/SurfaceTexture) 与 [NDK Media / ImageReader](https://developer.android.com/ndk/reference/group/media)。
