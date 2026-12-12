# mygo-gpusurface 软件需求规格说明书（SRS）

**项目名称：** mygo-gpusurface  
**文档版本：** 2.0  
**文档日期：** 2026-12-12  
**项目类型：** 独立第三方 Go GPU 视频显示基础设施  
**开发语言：** Go  
**GUI 框架：** MyGo  
**首批目标平台：** Windows、Linux、macOS  
**后续目标平台：** Android、iOS  
**开发方式：** 基于当前仓库已有源码持续重构、扩展和测试  
**目标用户：** Go 应用开发者、视频播放器开发者、远程桌面开发者、AI 编程代理

---

# 第一章 项目概述

## 1.1 项目背景

当前 `mygo-gpusurface` 仓库已经包含 GPU Surface 原始实现。

本项目不需要重新下载、复制或抽取 GPU Surface 代码，而是直接基于当前仓库进行开发。

目前计划开发两类使用 GPU 视频显示能力的应用。

### 应用 A：MyGo + libmpv 视频播放器

技术组成：

- MyGo：GUI 界面。
- libmpv：视频播放引擎。
- purego：调用 libmpv 原生动态库。
- GPU：视频硬件解码和渲染。
- mygo-gpusurface：视频纹理显示。

目标数据流：

```text
MP4 / MKV / 网络视频
          │
          ▼
        libmpv
          │
          ▼
    硬件视频解码
          │
          ▼
  mpv Render API
          │
          ▼
     GPU Texture
          │
          ▼
    mygo-gpusurface
          │
          ▼
       MyGo UI
          │
          ▼
         屏幕
```

### 应用 B：MyGo 远程桌面控制端

技术组成：

- MyGo：GUI 界面。
- UDP：视频数据传输。
- hwmediacodec：视频硬件解码。
- mygo-gpusurface：解码后 GPU 视频帧显示。

目标数据流：

```text
远程桌面 UDP 视频数据
          │
          ▼
     H.264 / HEVC
          │
          ▼
     hwmediacodec
          │
          ▼
       GPU Frame
          │
          ▼
   GPU Frame Adapter
          │
          ▼
    mygo-gpusurface
          │
          ▼
        MyGo UI
          │
          ▼
         屏幕
```

两种应用的视频来源不同，但最终都需要将 GPU 图像显示到 MyGo 界面。

因此需要构建统一的 GPU 视频显示基础设施。

## 1.2 项目核心目标

将 `mygo-gpusurface` 完善为一个独立、通用、可复用的 Go 第三方库。

必须满足：

1. 可以作为独立 Go Module 被其他项目引用。
2. 核心库不依赖 libmpv。
3. 核心库不依赖 hwmediacodec。
4. 核心库不依赖远程桌面协议。
5. 可以嵌入 MyGo GUI。
6. 可以接收外部 GPU 纹理。
7. 可以提供 GPU RenderTarget 供外部渲染器绘制。
8. 支持 GPU 纹理合成与显示。
9. 支持多种视频像素格式。
10. 支持不同色彩空间和色彩范围。
11. 支持 GPU 同步和资源生命周期管理。
12. 支持窗口缩放、画面裁剪、宽高比控制。
13. 支持不同视频帧调度策略。
14. 尽可能避免 GPU → CPU → GPU 数据复制。
15. 支持 Windows、Linux、macOS。
16. 为 Android、iOS 保留扩展能力。
17. 提供完整的示例、测试和文档。

## 1.3 核心设计原则

**GPUSurface 是 GPU 视频显示库，不是视频解码库。**

它只负责：

- GPU 图像资源接入。
- GPU 纹理管理。
- GPU 纹理转换。
- GPU 视频合成。
- GPU 同步。
- 视频显示。
- MyGo 集成。

不负责：

- 视频文件解封装。
- 视频编解码。
- 音频处理。
- 网络协议。
- 视频流传输。
- 远程控制。
- 播放器业务逻辑。

## 1.4 非功能目标

| 指标     | 目标                               |
| -------- | ---------------------------------- |
| 独立性   | 独立 Go Module                     |
| 可复用性 | 同时适配播放器和远程桌面           |
| 可维护性 | 清晰的公共 API 和平台隔离          |
| 性能     | GPU 优先、低 CPU 开销              |
| 延迟     | 支持低延迟视频显示                 |
| 稳定性   | 无持续性 GPU 资源泄漏              |
| 可扩展性 | 可新增 GPU 后端                    |
| 可测试性 | 单元、集成、性能、压力测试         |
| 可移植性 | 不将平台私有类型强制暴露到通用 API |

---

# 第二章 当前项目分析要求

## 2.1 开发基础

当前仓库已经存在原始 GPU Surface 代码。

开发人员或 AI 必须首先检查当前仓库。

**禁止重新创建一套与现有实现重复的 GPU Surface。**

不得在未检查源码的情况下直接删除、替换或重写现有实现。

## 2.2 源码分析流程

### 步骤 1：检查仓库

执行：

```bash
pwd
git status --short
git log -5 --oneline
go version
go env GOOS GOARCH CGO_ENABLED
go list -m all
```

检查：

- 项目目录结构。
- Go Module 名称。
- 当前 Go 版本。
- 当前依赖版本。
- 已实现的平台。
- 构建标签。
- GPU 相关文件。
- MyGo 相关接口。
- 已存在的测试和示例。

如果不是 Git 仓库，应记录该事实，不得伪造提交历史。

### 步骤 2：分析每个源文件

建立文件分析表：

| 文件         | 当前职责 | 是否保留 | 是否修改 | 修改原因 |
| ------------ | -------- | -------- | -------- | -------- |
| 实际文件路径 | 实际实现 | 是/否    | 是/否    | 具体说明 |

必须根据真实文件生成表格，不得凭空编造文件名。

### 步骤 3：分析现有功能

必须确定：

- 是否已经实现 D3D11。
- 是否已经实现 Vulkan。
- 是否已经实现 Metal。
- 是否已经实现 OpenGL。
- 是否支持外部纹理。
- 是否支持 MyGo 自定义渲染。
- 是否存在 CPU 回读。
- 是否支持 GPU 资源共享。
- 是否支持窗口 Resize。
- 是否有 GPU 同步机制。
- 是否有纹理生命周期管理。
- 是否有帧调度逻辑。

所有功能使用以下状态标记：

- 已实现且已测试。
- 已实现但未测试。
- 部分实现。
- 尚未实现。
- 当前环境无法验证。

### 步骤 4：建立能力矩阵

必须输出：

| 功能              | Windows | Linux  | macOS  |
| ----------------- | ------- | ------ | ------ |
| GPU Device        | 待调查  | 待调查 | 待调查 |
| 外部纹理输入      | 待调查  | 待调查 | 待调查 |
| 外部 RenderTarget | 待调查  | 待调查 | 待调查 |
| GPU 色彩转换      | 待调查  | 待调查 | 待调查 |
| MyGo 合成         | 待调查  | 待调查 | 待调查 |
| GPU 同步          | 待调查  | 待调查 | 待调查 |
| 资源释放          | 待调查  | 待调查 | 待调查 |

不得将“代码存在”等同于“功能已通过验证”。

## 2.3 依赖整理

必须检查当前代码是否存在：

- 不必要的业务依赖。
- 不必要的编解码依赖。
- 平台之间的循环依赖。
- 不兼容的 MyGo API。
- 不稳定的内部接口。
- 只能在单个平台编译的公共代码。

目标是：

```text
mygo-gpusurface
       │
       ├── Go Standard Library
       │
       ├── MyGo
       │
       └── Platform GPU APIs
```

平台 API 依赖应由构建标签和平台包隔离。

## 2.4 源码保留原则

现有代码优先保留。

只有符合以下情况才允许重构：

1. 阻碍独立 Go Module 使用。
2. 与当前 MyGo API 不兼容。
3. 存在资源泄漏。
4. 存在 GPU 同步问题。
5. 无法支持外部 GPU 纹理。
6. 存在明显重复实现。
7. 无法满足跨平台抽象要求。
8. 存在错误的生命周期管理。

重构必须说明原因并补充回归测试。

---

# 第三章 总体架构设计

## 3.1 架构图

```text
┌───────────────────────────────────┐
│            Applications           │
│                                   │
│   libmpv Player                   │
│   Remote Desktop                  │
│   Camera Preview                  │
│   Other GPU Video Applications    │
└────────────────┬──────────────────┘
                 │
                 ▼
┌───────────────────────────────────┐
│        Source Adapters            │
│                                   │
│   External Texture Adapter        │
│   External Renderer Adapter       │
│   CPU Fallback Adapter            │
└────────────────┬──────────────────┘
                 │
                 ▼
┌───────────────────────────────────┐
│          GPUSurface Core          │
│                                   │
│   Surface                         │
│   GPUFrame                        │
│   RenderTarget                    │
│   Frame Scheduler                 │
│   Texture Manager                 │
│   Color Management                │
│   GPU Synchronization             │
│   Resource Lifecycle              │
└────────────────┬──────────────────┘
                 │
                 ▼
┌───────────────────────────────────┐
│          GPU Backends             │
│                                   │
│   D3D11                           │
│   Vulkan                          │
│   Metal                           │
│   OpenGL / OpenGL ES              │
└────────────────┬──────────────────┘
                 │
                 ▼
┌───────────────────────────────────┐
│         MyGo Integration          │
│                                   │
│   GPU Video Widget                │
│   Layout                          │
│   Composition                     │
│   Repaint Scheduling              │
└────────────────┬──────────────────┘
                 │
                 ▼
              Display
```

## 3.2 模块划分

### Core 模块

负责：

- 公共 API。
- Surface 状态。
- Frame 元数据。
- 队列策略。
- 错误定义。
- 生命周期。
- 后端能力查询。

### GPU 模块

负责：

- GPU Device。
- Texture。
- RenderTarget。
- Shader。
- GPU Copy。
- GPU Synchronization。
- Color Conversion。

### MyGo 模块

负责：

- UI Widget。
- 视频区域。
- 布局。
- 重绘请求。
- UI/GPU 线程协调。
- 与 MyGo 渲染器集成。

### Adapter 模块

负责不同视频来源的适配。

建议将 libmpv 和 hwmediacodec 的具体适配器保留在对应应用仓库，或独立的可选扩展模块中。

### Testing 模块

负责：

- API 单元测试。
- GPU 集成测试。
- 视频纹理测试。
- 性能测试。
- 资源生命周期测试。
- 平台兼容性测试。

---

# 第四章 项目目录结构

建议在保留现有代码的前提下逐步整理为：

```text
mygo-gpusurface/
│
├── go.mod
├── go.sum
├── README.md
├── LICENSE
│
├── surface.go
├── frame.go
├── texture.go
├── target.go
├── format.go
├── color.go
├── options.go
├── errors.go
├── capabilities.go
│
├── internal/
│   ├── lifecycle/
│   ├── scheduler/
│   ├── resources/
│   └── shader/
│
├── backend/
│   ├── d3d11/
│   ├── vulkan/
│   ├── metal/
│   └── opengl/
│
├── mygo/
│   ├── widget.go
│   ├── layout.go
│   └── lifecycle.go
│
├── examples/
│   ├── basic/
│   ├── external-texture/
│   ├── render-target/
│   ├── animation/
│   └── multi-surface/
│
├── tests/
│   ├── integration/
│   ├── performance/
│   └── stress/
│
├── docs/
│   ├── architecture.md
│   ├── api.md
│   ├── lifecycle.md
│   ├── backends.md
│   ├── performance.md
│   ├── testing.md
│   └── development-status.md
│
└── scripts/
```

**说明：以上为目标目录，不要求直接覆盖现有目录。**

开发时应首先建立现有目录与目标模块的对应关系，逐步迁移。

---

# 第五章 核心 API 设计

本章接口为设计契约草案，不代表当前仓库已经实现。

正式开发前必须结合现有源码和 MyGo API 确认。

## 5.1 Backend

```go
type Backend uint8

const (
    BackendUnknown Backend = iota
    BackendD3D11
    BackendVulkan
    BackendMetal
    BackendOpenGL
)
```

要求：

- 支持查询当前 GPU 后端。
- 支持后端能力检测。
- 不支持时返回明确错误。
- 不允许将软件渲染伪装为硬件后端。

## 5.2 PixelFormat

```go
type PixelFormat uint32

const (
    FormatUnknown PixelFormat = iota

    FormatRGBA8
    FormatBGRA8

    FormatNV12
    FormatP010

    FormatRGB10A2
    FormatRGBA16F
)
```

格式要求：

| 格式    | 主要用途          |
| ------- | ----------------- |
| RGBA8   | 通用 RGB 纹理     |
| BGRA8   | D3D11 常见输出    |
| NV12    | 8-bit 4:2:0 视频  |
| P010    | 10-bit 4:2:0 视频 |
| RGB10A2 | 高精度 RGB 输出   |
| RGBA16F | HDR / 高精度合成  |

注意：

- 支持输入格式不代表支持直接渲染。
- 部分格式必须先进行 GPU 色彩转换。
- 必须查询当前 GPU 后端实际支持的格式。
- 不得假设所有 GPU 都支持全部格式。

## 5.3 ColorSpace

```go
type ColorSpace uint8

const (
    ColorSpaceUnknown ColorSpace = iota

    ColorSpaceBT601
    ColorSpaceBT709
    ColorSpaceBT2020
)
```

## 5.4 ColorRange

```go
type ColorRange uint8

const (
    ColorRangeUnknown ColorRange = iota

    ColorRangeLimited
    ColorRangeFull
)
```

应进一步提供：

- Transfer Function。
- Color Primaries。
- Matrix Coefficients。
- HDR Metadata。

不能仅通过 BT.2020 判断是否为 HDR。

## 5.5 FrameDesc

```go
type FrameDesc struct {
    Width  int
    Height int

    Format PixelFormat

    ColorSpace ColorSpace
    ColorRange ColorRange

    PTS int64
}
```

要求：

- PTS 使用纳秒作为统一时间单位。
- Width 和 Height 必须大于零。
- 对非法格式返回错误。
- 不允许忽略色彩范围。
- 必须保留扩展 HDR 元数据的能力。

## 5.6 GPUFrame

```go
type GPUFrame interface {
    Desc() FrameDesc

    Backend() Backend

    Release()
}
```

GPUFrame 表示 GPU 图像资源的一个使用权。

它不一定拥有底层 GPU 纹理。

必须区分：

- Borrowed：借用外部纹理。
- Retained：持有外部纹理引用。
- Owned：拥有纹理资源。

**Release() 的语义是释放当前帧持有的资源引用，不代表立即销毁底层 GPU 对象。**

实际实现必须防止重复释放、提前释放和 GPU 使用期间释放。

## 5.7 原生纹理接口

通用接口不得假设所有平台的原生纹理都可以用一个 `uintptr` 表示。

建议定义：

```go
type NativeTexture interface {
    Backend() Backend
    Desc() TextureDesc
}
```

平台包提供具体类型。

例如 Windows：

```go
type Texture struct {
    // 内部持有 ID3D11Texture2D
}
```

由 Windows 后端提供安全的原生对象访问方法。

必须明确：

- 原生句柄类型。
- 所属 GPU Device。
- 资源所有权。
- 线程限制。
- 同步方式。
- 引用计数。
- 有效生命周期。

## 5.8 Surface

建议公共接口：

```go
type Surface interface {
    Backend() Backend

    Resize(width, height int) error

    Submit(frame GPUFrame) error

    Render() error

    Close() error
}
```

行为要求：

**Resize**

- 更新显示目标尺寸。
- 不得提前销毁 GPU 正在使用的纹理。
- 必须处理零尺寸窗口。
- 必须处理最小化状态。

**Submit**

- 验证帧尺寸。
- 验证像素格式。
- 验证 GPU Backend。
- 验证 GPU Device 兼容性。
- 验证资源状态。
- 按队列策略接收帧。

**Render**

- 在正确的 GPU 线程执行。
- 使用有效 GPU 资源。
- 正确处理纹理同步。
- 执行视频画面合成。
- 不直接负责音视频同步。

**Close**

- 停止接收新帧。
- 清理待处理帧。
- 安全处理正在执行的 GPU 工作。
- 释放 GPU 资源。
- 多次调用必须安全。

## 5.9 RenderTarget

libmpv 等外部渲染器需要向 GPU 目标绘制。

建议：

```go
type RenderTarget interface {
    Backend() Backend

    Width() int
    Height() int

    Format() PixelFormat
}
```

必须额外设计：

```text
AcquireRenderTarget
        ↓
External GPU Render
        ↓
SubmitRenderTarget
        ↓
GPU Synchronization
        ↓
Surface Composition
        ↓
ReleaseRenderTarget
```

上述名称表示生命周期操作，正式函数签名由实现阶段确定。

**禁止在 GPU 渲染未完成时复用 RenderTarget。**

## 5.10 两种输入模式

### 模式 A：外部 GPU 纹理

```text
External GPU Texture
        ↓
Import / Retain
        ↓
GPUSurface
        ↓
MyGo
```

适用于：

- 硬件解码器。
- 摄像头。
- 屏幕采集。
- 其他 GPU 图像来源。

### 模式 B：外部 GPU 渲染

```text
GPUSurface
    ↓
Acquire RenderTarget
    ↓
External Renderer
    ↓
Render Into Target
    ↓
Submit Target
    ↓
MyGo
```

适用于：

- libmpv Render API。
- 自定义 GPU 视频渲染器。
- 外部图形处理模块。

**两个模式必须共享同一套纹理管理、画面合成和资源生命周期机制。**

---

# 第六章 GPU 设备管理

## 6.1 设备共享原则

优先复用 MyGo 当前使用的 GPU Device。

例如 Windows：

```text
MyGo
  │
  └── ID3D11Device
           │
           ├── MyGo Renderer
           │
           └── GPUSurface
                    │
                    ├── Texture
                    ├── RenderTarget
                    └── Shader
```

不得默认两个不同 D3D11 Device 创建的纹理可以直接互相使用。

## 6.2 设备兼容性检查

必须检查：

1. GPU Backend 是否相同。
2. GPU Adapter 是否兼容。
3. 资源是否属于当前 Device。
4. 纹理是否可采样。
5. 纹理是否可作为 RenderTarget。
6. 是否支持共享资源。
7. 是否支持需要的同步机制。

不兼容时：

- 优先返回明确错误。
- 可以提供显式 GPU 复制路径。
- 不允许未经验证直接访问外部纹理。
- 不允许静默使用 CPU 回退。

## 6.3 GPU Device Lost

必须处理：

- Device Removed。
- Device Reset。
- Surface Invalid。
- Swapchain Recreated。
- GPU Context Lost。

推荐状态：

```text
Ready
  ↓
DeviceLost
  ↓
Recreating
  ↓
Ready
```

如果无法恢复：

```text
DeviceLost
  ↓
Failed
```

要求：

- 停止使用无效 GPU 资源。
- 释放失效资源。
- 通知应用。
- 支持安全关闭。
- 在可恢复场景下重建纹理和渲染资源。

---

# 第七章 GPU 资源生命周期

## 7.1 资源状态

建议状态机：

```text
Created
   ↓
Available
   ↓
Acquired
   ↓
Rendering
   ↓
Submitted
   ↓
GPUInFlight
   ↓
Completed
   ↓
Available
```

销毁流程：

```text
Available / Completed
          ↓
       Closing
          ↓
       Destroyed
```

GPU 正在使用的资源必须等待完成或采用延迟释放。

## 7.2 资源所有权

必须区分：

| 资源类型     | 所有者       | 释放规则           |
| ------------ | ------------ | ------------------ |
| 内部纹理     | GPUSurface   | 库负责             |
| 外部借用纹理 | 调用者       | 库不得擅自销毁     |
| 外部保留引用 | 双方各持引用 | 分别释放           |
| RenderTarget | GPUSurface   | 完成后回收         |
| GPU Frame    | 按接口契约   | 显示完成后释放引用 |

## 7.3 资源同步

不得假设 CPU 函数返回就代表 GPU 已经完成执行。

必须区分：

- CPU 提交完成。
- GPU 命令执行完成。
- 纹理可以安全复用。
- 纹理可以安全销毁。

## 7.4 双缓冲与三缓冲

支持至少两种资源策略：

**双缓冲**

- 资源占用较低。
- 适合低延迟显示。
- 需要避免读写冲突。

**三缓冲**

- 更容易保持渲染流水线。
- 可能增加队列延迟。
- 适合连续视频播放。

缓冲数量应可配置，并受 GPU 内存预算约束。

---

# 第八章 GPU 渲染与色彩处理

## 8.1 RGB 输入

首版必须支持：

- BGRA8。
- RGBA8。

支持：

- 纹理采样。
- 缩放。
- 裁剪。
- Alpha 合成。
- 画面方向处理。

## 8.2 YUV 输入

后续必须支持：

- NV12。
- P010。

处理流程：

```text
NV12 / P010
      ↓
GPU Texture Sampling
      ↓
YUV → RGB Shader
      ↓
Color Range Conversion
      ↓
Color Space Conversion
      ↓
RGB Render Target
      ↓
MyGo Composition
```

禁止默认将 YUV 数据下载到 CPU 再转换。

## 8.3 色彩转换

至少考虑：

- BT.601。
- BT.709。
- BT.2020。
- Limited Range。
- Full Range。

必须正确处理 YUV 采样、色度位置和转换矩阵。

## 8.4 HDR

HDR 不属于首个 Windows MVP 的强制验收项目。

但架构必须允许后续实现：

- PQ。
- HLG。
- BT.2020。
- 10-bit 输出。
- FP16 RenderTarget。
- Tone Mapping。
- HDR 元数据。

不能将 P010 或 BT.2020 直接等同于完整 HDR 支持。

## 8.5 视频画面布局

支持：

```go
type ScaleMode uint8

const (
    ScaleContain ScaleMode = iota
    ScaleCover
    ScaleStretch
)
```

要求：

- 保持宽高比。
- 支持 Letterbox。
- 支持裁剪。
- 支持窗口 Resize。
- 支持高 DPI。
- 正确处理像素宽高比。

---

# 第九章 视频帧调度

## 9.1 调度模式

至少支持：

```go
type QueueMode uint8

const (
    QueueModeLatest QueueMode = iota
    QueueModeFIFO
)
```

### Latest 模式

适合远程桌面。

要求：

- 优先显示最新帧。
- 可以丢弃未提交到 GPU 的旧帧。
- 不得释放 GPU 正在使用的帧。
- 不得无限积压视频帧。

### FIFO 模式

适合需要顺序显示的场景。

要求：

- 按顺序处理帧。
- 队列容量有限。
- 队列满时行为明确。
- 不允许无限增长。

## 9.2 调度职责

GPUSurface 只负责显示调度。

不负责：

- 音频时钟。
- 网络抖动缓冲。
- 视频解码重排序。
- 播放器音画同步。

应用负责决定何时提交帧。

## 9.3 重绘策略

推荐：

```text
Frame Available
       ↓
Request Repaint
       ↓
GPU Render
       ↓
MyGo Composition
       ↓
Present
```

要求：

- 没有新帧时避免无意义的持续绘制。
- 可以响应 MyGo 自身的 UI 重绘。
- 可以响应窗口尺寸变化。
- 可以响应 GPU 资源重建。
- 不允许在不安全的回调线程直接执行 GPU 绘制。

---

# 第十章 Windows D3D11 实现规范

## 10.1 优先级

Windows D3D11 是第一阶段必须完成的 GPU 后端。

必须先实现真实 GPU 测试纹理显示，再接入播放器或远程桌面。

## 10.2 GPU 资源

必须实现：

- ID3D11Device 集成。
- ID3D11DeviceContext 使用。
- ID3D11Texture2D。
- Render Target View。
- Shader Resource View。
- GPU Shader。
- GPU 纹理合成。
- GPU 同步。
- 资源释放。

## 10.3 首版纹理格式

推荐：

```text
DXGI_FORMAT_B8G8R8A8_UNORM
```

推荐创建参数：

```text
Usage:
D3D11_USAGE_DEFAULT

BindFlags:
D3D11_BIND_RENDER_TARGET |
D3D11_BIND_SHADER_RESOURCE

SampleCount:
1
```

是否允许同时使用这些标志，必须结合实际资源用途与驱动能力验证。

## 10.4 外部纹理输入

必须支持：

```text
External ID3D11Texture2D
           ↓
Validate Device
           ↓
Validate Format
           ↓
Retain Resource
           ↓
Synchronize
           ↓
Shader Resource View
           ↓
MyGo Composition
```

需要验证：

- 纹理所属设备。
- BindFlags。
- 格式兼容性。
- 多采样状态。
- 纹理数组层。
- 共享资源限制。

## 10.5 外部 RenderTarget

必须支持：

```text
Acquire D3D11 RenderTarget
           ↓
External GPU Renderer
           ↓
Render
           ↓
GPU Synchronization
           ↓
GPUSurface Composition
```

## 10.6 D3D11 状态管理

外部渲染器可能修改 D3D11 管线状态。

必须避免：

- Shader 状态污染。
- RenderTarget 状态污染。
- Viewport 状态污染。
- 资源绑定冲突。
- 同一资源同时作为不兼容的输入和输出。
- 不安全的 Immediate Context 并发调用。

必须明确由谁负责保存、恢复或重新设置 GPU 状态。

---

# 第十一章 Linux Vulkan 实现规范

## 11.1 目标

实现与公共 API 兼容的 Vulkan 后端。

## 11.2 必须支持

- Vulkan Device 集成。
- Vulkan Image。
- Image View。
- Image Layout Transition。
- Descriptor Set。
- GPU Pipeline。
- GPU Synchronization。
- 外部纹理输入。
- 资源释放。
- MyGo 合成。

## 11.3 外部 GPU 资源

需要研究：

- DMA-BUF。
- Vulkan External Memory。
- Vulkan External Semaphore。
- VA-API 图像导出。
- DRM Format Modifier。
- 多平面图像格式。
- GPU 设备兼容性。

**不得假设 VA-API 解码输出可以直接作为 Vulkan Image 使用。**

必须验证实际驱动支持。

## 11.4 Linux 环境

至少区分：

- X11。
- Wayland。
- Intel GPU。
- AMD GPU。
- NVIDIA GPU。

测试结果必须标明 GPU、驱动、Mesa/Vulkan 版本和显示服务器。

---

# 第十二章 macOS Metal 实现规范

## 12.1 目标

实现 Metal GPU 后端。

## 12.2 必须支持

- MTLDevice。
- MTLTexture。
- MTLCommandQueue。
- MTLCommandBuffer。
- Metal Render Pipeline。
- GPU 同步。
- 外部纹理输入。
- MyGo 合成。

## 12.3 视频纹理互操作

重点支持：

- CVPixelBuffer。
- CVMetalTextureCache。
- CVMetalTexture。
- VideoToolbox 原生视频帧。

必须正确管理 Core Foundation 和 Metal 对象生命周期。

## 12.4 限制

不能默认 libmpv OpenGL Render API 可以直接向 Metal Texture 绘制。

如果无法直接共享 GPU 纹理，需要单独设计可行的桥接方案。

该方案必须经过真实 macOS 设备测试。

---

# 第十三章 Android / iOS 扩展规范

移动端属于后续阶段。

## 13.1 Android

目标：

- OpenGL ES。
- EGL。
- MediaCodec。
- Android Hardware Buffer。
- 外部 GPU 纹理互操作。

## 13.2 iOS

目标：

- Metal。
- VideoToolbox。
- CVPixelBuffer。
- CVMetalTextureCache。

## 13.3 公共 API 约束

公共 API 不得强制依赖：

- HWND。
- ID3D11Texture2D。
- VkImage。
- MTLTexture。

这些类型必须放入平台专用实现中。

---

# 第十四章 MyGo 集成规范

## 14.1 组件目标

提供可复用的视频显示组件。

建议 API：

```go
widget := gpusurface.NewWidget(...)
```

该代码为目标接口示意，正式签名必须根据当前 MyGo API 确定。

## 14.2 必须支持

- MyGo 布局。
- 视频显示区域。
- 动态 Resize。
- DPI 缩放。
- 全屏。
- 隐藏和显示。
- 窗口最小化和恢复。
- 画面缩放模式。
- GPU 资源生命周期。
- 重绘请求。
- 多个 Surface 实例。

## 14.3 GPU Device 共享

优先使用 MyGo 已有的 GPU Device。

如果当前 MyGo 不开放相关接口：

1. 定位实际源码。
2. 分析最小扩展方式。
3. 设计稳定的外部纹理接入接口。
4. 提供独立补丁。
5. 编写兼容性测试。
6. 记录对应 MyGo 版本。

不得通过不安全的内存偏移读取 MyGo 内部 GPU 对象。

## 14.4 多实例

必须支持：

```text
MyGo Window
    │
    ├── VideoSurface A
    │
    ├── VideoSurface B
    │
    └── VideoSurface C
```

不同 Surface 应能共享 GPU Device，但保持独立的：

- 纹理。
- 帧队列。
- 尺寸。
- 显示状态。
- 资源生命周期。

---

# 第十五章 libmpv 播放器接入规范

## 15.1 集成边界

libmpv 适配器不属于核心库的强制依赖。

建议由播放器项目实现。

## 15.2 Windows 数据流

```text
libmpv
   ↓
D3D11VA Hardware Decode
   ↓
mpv_render_context_render
   ↓
D3D11 RenderTarget
   ↓
mygo-gpusurface
   ↓
MyGo D3D11 Composition
   ↓
Display
```

## 15.3 实现步骤

1. 创建 MyGo 窗口。
2. 创建 GPUSurface。
3. 获取兼容的 D3D11 Device。
4. 使用 purego 加载 libmpv。
5. 创建 mpv 实例。
6. 创建 D3D11 Render Context。
7. 创建或获取 GPU RenderTarget。
8. 调用 mpv_render_context_render。
9. 同步 GPU 渲染结果。
10. 提交到 GPUSurface。
11. 请求 MyGo 重绘。
12. 正确释放所有资源。

## 15.4 重要要求

- 不将 mpv Render API 当成视频帧解码 API。
- 不要求 mpv 返回 NV12。
- 不强制读取 RGBA 到 CPU。
- 不允许无同步地复用 RenderTarget。
- 不允许在错误线程执行 GPU 渲染。
- 必须验证实际 libmpv 版本支持的 Render API。

## 15.5 验收

- 可以播放真实 MP4 文件。
- 支持暂停和 Seek。
- 支持窗口 Resize。
- 可以正确关闭播放器。
- 不出现持续性 GPU 资源泄漏。
- 不需要逐帧 GPU → CPU 回读。
- GPU 硬解状态由 libmpv 和系统工具实际验证。

---

# 第十六章 远程桌面接入规范

## 16.1 集成边界

远程桌面适配器不属于 GPUSurface 核心库的强制依赖。

## 16.2 目标数据流

```text
UDP Packets
    ↓
H.264 Bitstream
    ↓
hwmediacodec
    ↓
Hardware Decoder
    ↓
Native GPU Frame
    ↓
GPU Frame Adapter
    ↓
GPUSurface
    ↓
MyGo
```

## 16.3 原生帧要求

必须检查 hwmediacodec 是否提供：

- 原生 GPU 纹理。
- 原生解码表面。
- 纹理格式。
- GPU Device 信息。
- 帧生命周期管理。
- 同步机制。

如果当前版本不支持原生 GPU 帧输出：

1. 记录缺失能力。
2. 将解码器扩展作为独立任务。
3. 可以使用 CPU 上传作为兼容方案。
4. 不得把兼容方案标记为 GPU 原生零拷贝。

## 16.4 低延迟显示

远程桌面默认建议：

```text
QueueModeLatest
```

要求：

- 队列长度有限。
- 新帧优先。
- 可以丢弃过期帧。
- 不阻塞网络接收线程。
- 不阻塞解码器过长时间。
- 不释放 GPU 正在使用的资源。

## 16.5 验收

- 可以接收真实 H.264 视频流。
- 可以通过硬件解码器输出视频。
- 能够显示在 MyGo 界面。
- 可以实时 Resize。
- 可以统计 FPS 和丢帧。
- 可以统计显示队列延迟。
- GPU 资源正确释放。

Native GPU Frame 路径必须单独验证。

---

# 第十七章 错误处理规范

## 17.1 错误类型

至少定义：

```go
var (
    ErrUnsupportedBackend = errors.New(
        "unsupported GPU backend",
    )

    ErrUnsupportedFormat = errors.New(
        "unsupported pixel format",
    )

    ErrInvalidFrame = errors.New(
        "invalid GPU frame",
    )

    ErrDeviceMismatch = errors.New(
        "GPU device mismatch",
    )

    ErrDeviceLost = errors.New(
        "GPU device lost",
    )

    ErrSurfaceClosed = errors.New(
        "GPU surface closed",
    )
)
```

实际错误定义应放入公共错误模块。

## 17.2 错误传播

要求：

- 不允许忽略 GPU API 返回值。
- 不允许无条件 panic。
- 可恢复错误必须返回给调用者。
- 不可恢复设备错误必须进入明确状态。
- 日志必须包含 GPU Backend、操作和错误码。

## 17.3 线程错误

必须检测或约束：

- 错误线程访问 GPU Context。
- GPU 资源并发读写。
- Close 与 Render 并发。
- Resize 与 Submit 并发。
- 回调重入。

必须明确哪些 API 是线程安全的。

---

# 第十八章 测试规范

## 18.1 测试原则

所有测试分为：

1. 单元测试。
2. GPU 集成测试。
3. 功能测试。
4. 性能测试。
5. 稳定性测试。
6. 跨平台测试。

**编译通过不等于 GPU 渲染成功。**

## 18.2 单元测试

覆盖：

- PixelFormat。
- ColorSpace。
- FrameDesc。
- Surface 状态。
- 错误处理。
- Resize 参数。
- Close 生命周期。
- QueueMode。
- 帧队列边界。
- 资源所有权。
- 不兼容设备。
- 不支持格式。

执行：

```bash
go test ./...
go vet ./...
```

适用环境中执行：

```bash
go test -race ./...
```

Race Detector 不替代原生 GPU 同步测试。

## 18.3 GPU 测试 A：静态纹理

流程：

1. 创建真实 GPU Device。
2. 创建 GPU Texture。
3. 使用 GPU 绘制测试图案。
4. 提交到 GPUSurface。
5. 显示到 MyGo 窗口。
6. 验证颜色和方向。
7. 关闭窗口。
8. 验证资源释放。

通过标准：

- 图像正确显示。
- 无 GPU API 错误。
- 无资源泄漏。
- 不发生非预期 CPU 回读。

## 18.4 GPU 测试 B：动态纹理

流程：

1. 创建 GPU 纹理。
2. 使用 GPU 每帧更新图案。
3. 以 60 FPS 为目标运行。
4. 持续 60 秒。
5. 统计显示帧数。
6. 统计 GPU 时间。
7. 统计 CPU 时间。
8. 关闭并检查资源。

通过标准：

- 画面持续变化。
- 无死锁。
- 无异常闪烁。
- 无持续显存增长。

## 18.5 GPU 测试 C：Resize

测试尺寸：

```text
640×360
1280×720
1920×1080
2560×1440
3840×2160
```

反复切换。

必须检查：

- 纹理重建。
- 画面比例。
- GPU 同步。
- 旧资源释放。
- 窗口最小化。
- 零尺寸处理。

## 18.6 GPU 测试 D：外部纹理

流程：

1. 外部创建 GPU 纹理。
2. 填充真实 GPU 图像。
3. 传入 GPUSurface。
4. 执行 GPU 合成。
5. 显示画面。
6. 等待显示完成。
7. 释放纹理引用。

必须验证纹理没有提前释放。

## 18.7 GPU 测试 E：外部 RenderTarget

流程：

1. GPUSurface 创建 RenderTarget。
2. 外部 GPU 渲染器获取目标。
3. 渲染测试图案。
4. 提交目标。
5. GPUSurface 合成。
6. MyGo 显示。
7. 回收 RenderTarget。

必须验证 GPU 同步正确。

## 18.8 GPU 测试 F：不兼容设备

流程：

1. 创建不同 GPU Device。
2. 创建外部纹理。
3. 尝试直接提交。
4. 检查兼容性。
5. 验证返回错误或使用明确的共享路径。

不得发生崩溃或非法 GPU 访问。

## 18.9 GPU 测试 G：多实例

创建至少三个 Surface。

分别显示不同动态图案。

验证：

- 独立尺寸。
- 独立帧队列。
- 资源不串扰。
- 关闭一个 Surface 不影响其他 Surface。
- 共享 Device 正确管理。

---

# 第十九章 性能测试规范

## 19.1 测试分辨率

| 分辨率    | 目标帧率 |
| --------- | -------- |
| 1280×720  | 60 FPS   |
| 1920×1080 | 60 FPS   |
| 2560×1440 | 60 FPS   |
| 3840×2160 | 60 FPS   |

4K60 只要求在具备相应 GPU 和显示能力的环境中验证。

## 19.2 统计指标

必须提供：

- Submitted FPS。
- Rendered FPS。
- Presented FPS（在可测量时）。
- Dropped Frames。
- CPU Render Time。
- GPU Render Time。
- Frame Queue Depth。
- Queue Wait Time。
- GPU Memory Usage。
- Go Allocations/frame。
- GPU Resource Count。
- Submit-to-Present Latency（可测量时）。

不能把 CPU 提交帧率直接当成实际屏幕显示帧率。

## 19.3 性能目标

Windows D3D11 MVP：

- 1080p60 流畅显示。
- 无持续性 GPU 队列积压。
- 无持续性显存增长。
- 稳态渲染路径尽量实现 0 Go Heap Allocations/frame。
- 不发生逐帧 CPU 回读。
- 低延迟模式下优先显示最新帧。

性能测试必须记录：

- CPU。
- GPU。
- 驱动版本。
- 操作系统版本。
- 显示器刷新率。
- 分辨率。
- 像素格式。
- 缓冲数量。
- 测试时长。

---

# 第二十章 零拷贝验证规范

## 20.1 定义

必须区分：

**CPU Zero Readback**

视频帧显示过程中不发生 GPU → CPU 像素回读。

**GPU-only**

视频图像处理和传递始终保持在 GPU 路径中。

**GPU Zero Copy**

在明确的处理阶段中没有额外 GPU 纹理复制。

**End-to-End Zero Copy**

从指定的源资源到最终消费路径不存在不必要的像素复制。

这些概念不能混用。

## 20.2 验证项目

必须检查：

1. 是否发生 GPU → CPU Readback。
2. 是否发生 CPU → GPU Upload。
3. 是否发生 GPU Texture Copy。
4. 是否发生跨 GPU Device Copy。
5. 是否发生 GPU 色彩转换。
6. 是否使用硬件解码。
7. 是否存在软件解码回退。

## 20.3 推荐工具

Windows：

- PIX。
- GPUView。
- D3D11 Debug Layer。

Linux：

- RenderDoc。
- Vulkan Validation Layers。
- GPU 驱动分析工具。

macOS：

- Xcode Metal Debugger。
- Instruments。

## 20.4 验收原则

没有分析证据，不允许宣称严格零拷贝。

必须明确写出实际达到的是：

- CPU 回读消除。
- GPU-only。
- 同设备纹理共享。
- GPU 内部复制。
- 严格零拷贝。

---

# 第二十一章 稳定性测试

## 21.1 长时间运行

至少连续运行 8 小时。

检查：

- GPU 内存。
- CPU 内存。
- 资源句柄。
- 帧率。
- 错误日志。
- GPU 设备状态。

## 21.2 压力测试

至少执行：

- Surface 创建销毁 1000 次。
- Resize 1000 次。
- 视频源切换 100 次。
- 隐藏/显示 100 次。
- 最小化/恢复 100 次。
- 多 Surface 同时渲染。
- 非法纹理输入。
- Close 与 Render 并发测试。

## 21.3 验收标准

- 无崩溃。
- 无死锁。
- 无非法资源访问。
- 无重复释放。
- 无持续性 GPU 内存泄漏。
- 无持续性 CPU 内存泄漏。
- 设备错误能够安全处理。

---

# 第二十二章 开发阶段与具体实施流程

## Milestone 0：现有源码调查

目标：

明确当前仓库已经具备什么能力。

任务：

1. 读取全部现有源码。
2. 分析 Go Module。
3. 分析 GPU Backend。
4. 分析 MyGo 集成。
5. 分析资源生命周期。
6. 分析外部纹理能力。
7. 运行现有测试。
8. 输出能力矩阵。

交付：

```text
docs/current-architecture.md
docs/current-capabilities.md
docs/refactoring-plan.md
```

完成标准：

能够明确指出下一阶段需要修改哪些真实文件和函数。

## Milestone 1：独立库架构整理

目标：

形成稳定的第三方 Go Module。

任务：

1. 整理公共 API。
2. 整理平台实现。
3. 清理不必要依赖。
4. 保留已有正确实现。
5. 增加统一错误处理。
6. 增加生命周期接口。
7. 编写基础单元测试。

验收：

```bash
go mod tidy
go test ./...
go vet ./...
```

全部通过。

## Milestone 2：Windows D3D11 GPU Surface

目标：

真实 GPU 纹理可以显示到 MyGo。

任务：

1. 获取兼容的 D3D11 Device。
2. 创建 GPU Texture。
3. 创建 Shader Resource View。
4. 实现 GPU 纹理合成。
5. 实现 Resize。
6. 实现资源释放。
7. 实现动态测试纹理。

验收：

运行真实 MyGo GPU 测试程序，画面持续更新。

## Milestone 3：外部 GPU 纹理输入

目标：

允许外部应用提交 GPU Texture。

任务：

1. 实现纹理导入。
2. 实现设备兼容性检查。
3. 实现资源引用管理。
4. 实现 GPU 同步。
5. 实现帧提交。
6. 实现帧释放。

验收：

外部创建的 D3D11 纹理能够正确显示。

## Milestone 4：外部 RenderTarget

目标：

允许 libmpv 等外部渲染器直接绘制到 GPUSurface 管理的纹理。

任务：

1. 实现 RenderTarget 创建。
2. 实现 Acquire。
3. 实现外部渲染提交。
4. 实现同步。
5. 实现 Present 前的合成。
6. 实现资源回收。

验收：

外部 GPU 渲染器能够直接绘制测试图案。

## Milestone 5：MyGo 视频组件

目标：

形成可复用的视频 Widget。

任务：

1. 集成 MyGo 布局。
2. 实现视频显示区域。
3. 实现 Contain/Cover/Stretch。
4. 实现 DPI。
5. 实现 Resize。
6. 实现隐藏/恢复。
7. 实现重绘调度。
8. 实现多实例。

验收：

多个视频组件能够同时显示不同 GPU 图像。

## Milestone 6：libmpv 集成验证

目标：

验证播放器场景。

任务：

1. 编写独立 libmpv Adapter。
2. 使用 purego 调用 libmpv。
3. 创建 D3D11 Render Context。
4. 获取 GPUSurface RenderTarget。
5. 执行 mpv_render_context_render。
6. 显示真实视频。
7. 验证 GPU 路径。

验收：

真实视频可以在 MyGo 中播放。

## Milestone 7：远程桌面集成验证

目标：

验证远程视频场景。

任务：

1. 实现 GPU Frame Adapter。
2. 对接 hwmediacodec。
3. 验证原生 GPU 帧输出。
4. 实现低延迟队列。
5. 实现 GPU 纹理显示。
6. 统计帧率和延迟。

验收：

真实远程视频可以显示。

如原生 GPU 帧能力缺失，必须记录阻塞，不得伪造完成状态。

## Milestone 8：Linux Vulkan

目标：

实现 Linux GPU 后端。

任务：

1. Vulkan Device 集成。
2. Vulkan Image。
3. 外部资源导入。
4. GPU 同步。
5. MyGo 合成。
6. Wayland/X11 测试。

验收：

真实 Linux GPU 测试通过。

## Milestone 9：macOS Metal

目标：

实现 macOS GPU 后端。

任务：

1. Metal Device 集成。
2. Metal Texture。
3. 外部资源导入。
4. GPU 同步。
5. MyGo 合成。
6. VideoToolbox 互操作验证。

验收：

真实 macOS GPU 测试通过。

## Milestone 10：稳定性、性能与发布

目标：

交付可复用的第三方库。

任务：

1. 完成压力测试。
2. 完成性能测试。
3. 完成跨平台编译。
4. 完成 API 文档。
5. 完成示例。
6. 完成版本管理。
7. 完成发布检查。

验收：

所有已声明支持的平台和功能均有测试证据。

---

# 第二十三章 AI 编程执行规范

## 23.1 基本规则

负责开发的 AI 必须遵守：

1. 先阅读源码。
2. 再分析实际 API。
3. 再制定修改计划。
4. 每次只实现可验证的功能。
5. 修改后立即编译。
6. 编译通过后运行测试。
7. 测试失败必须修复。
8. 不得通过删除需求绕过错误。
9. 不得编造不存在的 API。
10. 不得声称未运行的测试已经通过。

## 23.2 禁止行为

禁止：

- 重新下载或复制原始 GPUSurface。
- 无故重写现有正确代码。
- 用 Mock 代替正式 GPU 实现。
- 用 CPU Bitmap 冒充 GPU Texture。
- 用空函数冒充已完成功能。
- 忽略 GPU API 错误。
- 将未验证功能标记为完成。
- 为通过测试而删除测试。
- 将平台不支持静默处理为成功。
- 在没有 GPU 的环境中声称 GPU 集成测试通过。

## 23.3 单任务开发流程

每个任务必须执行：

```text
1. 阅读相关源码
        ↓
2. 明确需要修改的文件
        ↓
3. 确认实际 API
        ↓
4. 编写最小实现
        ↓
5. 编译
        ↓
6. 单元测试
        ↓
7. GPU 集成测试
        ↓
8. 修复问题
        ↓
9. 更新文档
        ↓
10. 输出结果
```

## 23.4 每次开发必须提交的报告

```text
任务名称：

任务目标：

修改文件：

新增接口：

实际实现：

编译命令：

编译结果：

测试命令：

测试结果：

GPU 验证结果：

未解决问题：

下一步计划：
```

## 23.5 平台测试限制

如果当前开发环境没有 Windows GPU：

- 可以进行 Windows 交叉编译。
- 可以检查平台 API 声明。
- 可以编写测试。
- 不允许声称真实 D3D11 渲染测试通过。

Linux、macOS 同理。

## 23.6 阶段完成规则

一个 Milestone 只有满足以下条件才能标记完成：

- 核心功能真实实现。
- 编译通过。
- 单元测试通过。
- 必需的 GPU 集成测试通过。
- 没有阻断级错误。
- 文档已更新。
- 示例可运行。
- 已知限制明确记录。

---

# 第二十四章 交付要求

## 24.1 源码

交付完整可编译的 Go Module。

## 24.2 示例

至少提供：

```text
examples/
├── basic/
├── external-texture/
├── render-target/
├── animation/
└── multi-surface/
```

每个示例必须：

- 可以独立编译。
- 有运行说明。
- 使用真实 API。
- 不依赖未实现的伪代码。

## 24.3 文档

必须提供：

```text
docs/
├── architecture.md
├── api.md
├── backends.md
├── lifecycle.md
├── synchronization.md
├── performance.md
├── testing.md
└── development-status.md
```

## 24.4 发布规范

正式发布前必须：

1. 确认 Module Path。
2. 固定兼容的 MyGo 版本范围。
3. 检查许可证。
4. 运行完整测试。
5. 生成版本标签。
6. 编写 Changelog。
7. 明确各平台支持状态。

不得在未通过平台测试时宣称该平台正式支持。

---

# 第二十五章 最终验收标准

## 25.1 基础库验收

- 可以通过 Go Modules 引用。
- 不强制依赖 libmpv。
- 不强制依赖 hwmediacodec。
- 公共 API 清晰。
- 平台实现隔离。
- 资源生命周期正确。

## 25.2 GPU 功能验收

- 可以显示真实 GPU 纹理。
- 可以接收外部 GPU 纹理。
- 可以提供外部 RenderTarget。
- 可以执行 GPU 视频合成。
- 可以正确 Resize。
- 可以正确释放 GPU 资源。
- 可以处理不兼容 GPU 设备。

## 25.3 MyGo 验收

- 可以嵌入 MyGo。
- 可以参与 UI 布局。
- 可以正确重绘。
- 可以支持多个视频组件。
- 不影响普通 MyGo UI 绘制。

## 25.4 播放器验收

- libmpv 可以向 GPU RenderTarget 绘制。
- 视频能够显示到 MyGo。
- 不要求逐帧 CPU 回读。
- 播放、暂停、Seek 正常。
- 关闭时资源正确释放。

## 25.5 远程桌面验收

- 可以接收外部 GPU 解码帧。
- 可以使用低延迟队列。
- 可以显示真实远程视频。
- 可以统计帧率和丢帧。
- GPU Frame 生命周期正确。

## 25.6 最终成功条件

项目最终应实现：

```text
                  Applications
                       │
           ┌───────────┴───────────┐
           │                       │
      libmpv Player           Remote Desktop
           │                       │
           ▼                       ▼
    External Renderer       Native GPU Frame
           │                       │
           └───────────┬───────────┘
                       │
                       ▼
                mygo-gpusurface
                       │
              ┌────────┼────────┐
              │        │        │
              ▼        ▼        ▼
            D3D11    Vulkan    Metal
              │        │        │
              └────────┼────────┘
                       │
                       ▼
                    MyGo UI
                       │
                       ▼
                    Display
```

---

# 第二十六章 最终 AI 开发执行指令

你是一名熟悉 Go、MyGo、D3D11、Vulkan、Metal、GPU 纹理管理和跨平台原生渲染的高级软件工程师。

请严格按照本软件需求规格说明书开发 `mygo-gpusurface`。

## 当前项目状态

当前仓库已经包含 GPUSurface 原始代码。

不得重新下载、复制或抽取 GPUSurface 原始实现。

必须以当前仓库为开发基础。

## 最终目标

将当前项目完善为一个独立、可复用、跨平台的 GPU 视频显示库。

它必须能够同时服务：

1. MyGo + libmpv 视频播放器。
2. MyGo + hwmediacodec 远程桌面控制端。
3. 未来其他 GPU 视频应用。

## 执行顺序

严格按照以下顺序开发：

1. 分析当前仓库源码。
2. 分析当前 MyGo GPU 接口。
3. 输出已有能力和缺失能力。
4. 整理独立 Go Module。
5. 完善 Windows D3D11 GPU Surface。
6. 实现外部 GPU 纹理输入。
7. 实现外部 GPU RenderTarget。
8. 实现 MyGo 视频组件。
9. 实现真实 GPU 测试。
10. 验证 libmpv 接入。
11. 验证远程桌面接入。
12. 实现 Linux Vulkan。
13. 实现 macOS Metal。
14. 完成性能、稳定性及跨平台测试。
15. 完善文档并准备发布。

## 核心约束

- 保留并复用当前正确实现。
- 不引入不必要的业务依赖。
- 不使用虚假的 GPU 实现。
- 不使用 Mock 冒充生产功能。
- 不将 CPU 回退称为 GPU 零拷贝。
- 不忽略 GPU 同步。
- 不忽略资源生命周期。
- 不假设 MyGo 存在未经确认的接口。
- 不在没有测试证据的情况下宣称功能完成。
- 不在当前阶段完成之前跳到后续阶段。

## 第一项任务

现在开始执行 **Milestone 0：当前仓库源码分析与技术可行性验证**。

请首先：

1. 读取当前仓库所有相关源文件。
2. 输出实际目录结构。
3. 分析现有公共 API。
4. 分析现有 GPU 后端。
5. 分析 MyGo 集成机制。
6. 分析 GPU 纹理所有权与同步。
7. 确认外部纹理输入是否已经存在。
8. 确认外部 RenderTarget 是否已经存在。
9. 列出需要修改的具体文件和函数。
10. 输出 Windows D3D11 MVP 开发计划。

**完成 Milestone 0 后，先提交分析报告和下一阶段任务清单，再开始正式代码修改。**

最终交付必须是可以编译、运行、测试，并能够被播放器和远程桌面项目共同使用的真实 GPU 视频显示库。
