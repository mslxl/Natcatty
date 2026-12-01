# Neovide 六种 Cursor VFX 实现解析与 MyGo Painter 移植规格

Status: research
Date: 2026-12-01
Scope: 只核实 Neovide（`neovide/neovide`）的六种光标 VFX：粒子拖尾 `railgun` / `torpedo` / `pixiedust`，到位高亮 `sonicboom` / `ripple` / `wireframe`。覆盖生成条件与公式、粒子数与余数、速度/旋转/寿命/颜色、形状与绘制、alpha 曲线、重启条件、多特效合成、全部参数默认值与文档差异，并映射到 MyGo Painter 的绘制原语、图层语义与性能预算。结论全部来自固定 commit 的一手源码与官方文档；MyGo 部分来自固定版本模块源码。

Sources verified against (2026-12-01 查询/克隆):

- `neovide/neovide` `main` @ `ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0`（commit 时间 2026-11-30 22:23:46 +0100，标题 `fix: make startup message capture opt-in (#3660)`）。`git clone --depth 1 https://github.com/neovide/neovide` 后 `git rev-parse HEAD` 与 `git log -1` 均已核对，与 ticket 钉住的 SHA 完全一致。
- 同一 SHA 的源码：`src/renderer/cursor_renderer/cursor_vfx.rs`（全部 505 行）、`src/renderer/cursor_renderer/mod.rs`（VFX 调用与参数）、`src/renderer/animation_utils.rs`（`ease`/`ease_in_quad`）。
- 同一 SHA 的官方文档：`website/docs/configuration.md`（`Cursor Particles` 章节 L1297 起）。
- MyGo `github.com/egoist/mygo@v0.10.0`，本地模块缓存 `/Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0`：`ui/paint.go`、`ui/color.go`、`ui/path.go`、`ui/glyphs.go`、`ui/element.go`、`ui/repaint.go`、`ui/zindex.go`、`ui/api_gen.go`。仓库 `go.mod` 声明 `github.com/egoist/mygo v0.10.0` 并通过 `replace => ./third_party/mygo` 从 submodule 构建（`go.mod#L21`、`#L117`）；本 worktree 的 `third_party/mygo` 未检出，故以钉住的 `v0.10.0` 模块源码为准确认签名。
- 下文 Neovide 行号均以 `ee4fbb2c…` 为准；MyGo 行号均以 `mygo@v0.10.0` 为准。

## 1. 结论

1. **VFX 分两类，状态与触发完全不同。** 粒子拖尾（`railgun`/`torpedo`/`pixiedust`）是 `ParticleTrail`：按“本帧光标中心目标点的位移”增量生成粒子，逐帧积分位置/速度并到期删除（[cursor_vfx.rs#L247-L387](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L247-L387)）。到位高亮（`sonicboom`/`ripple`/`wireframe`）是 `PointHighlight`：光标 grid 位置变化或光标形状改变时 `restart`，`t` 在 `highlight_lifetime` 内从 0 增到 1，按 `t` 画扩张的实心圆/空心圆/空心方框（[#L150-L236](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L150-L236)）。
2. **两者的中心都用“光标目标中心” `center_destination`，不是弹簧动画中的实时角点。** `animate` 用 `destination + cursor_dimensions/2` 得到中心并传给所有 VFX（[mod.rs#L495](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L495)、[#L547-L565](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L547-L565)）。因此高亮/拖尾在目标格触发，可能先于光标矩形“吸附到位”出现；`immediate_movement`（关闭插入/命令行动画）会禁止粒子生成，但不阻止 `PointHighlight` 扩张。
3. **粒子数公式 = `floor((本次位移距离 / 单元格高) * density + 上帧余数)`，余数跨帧累积。** 生成只发生在“本帧中心目标 ≠ 上一帧中心目标”且非 `immediate_movement` 时；每个粒子初始寿命为 `(i+1)/n * particle_lifetime`，颜色取光标背景色（[cursor_vfx.rs#L313-L378](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L313-L378)）。
4. **三种拖尾的速度/位置/旋转各不相同。** `railgun`：沿运动线段均匀布点，速度方向按 `sin/cos(phase)` 摆动、大小 `2*speed`，旋转恒为 `π*curl`。`torpedo`：沿线段随机布点并下移半格，速度 = 归一化(随机方向 − 1.5×运动方向)×`speed`（向后喷），旋转随机 `±π/4*curl`。`pixiedust`：随机布点并下移半格，速度 = `(rand.x*0.5, 0.4+|rand.y|)*3*speed`（主要向下），旋转同 `torpedo`（[#L332-L370](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L332-L370)）。
5. **绘制形状与 alpha。** `railgun`/`torpedo`：**空心圆**（描边宽 `cell_height*0.2`，直径 `cell_width*0.5*剩余寿命比例`，随寿命缩小）；`pixiedust`：**实心小方块**（边长 `cell_width*0.2`，不缩）；alpha 都是“剩余寿命比例 × `vfx_opacity`”线性衰减。高亮的 alpha 是 `vfx_opacity*(1−t²)`（二次淡出），半径线性增长到 `1.5*cell_height`（源码里的 `radius` 实际是直径 `3*cell_height*t`）（[#L393-L436](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L393-L436)、[#L204-L234](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L204-L234)）。
6. **`VfxModeList` 里的每种模式各自独立。** 每种模式创建一个独立 VFX 对象（独立粒子表、独立 RNG、独立 `previous_dest`/`count_reminder`/`t`），但在同一帧用同一套全局参数、同一 `base_color`；渲染顺序 = 列表顺序，后列出的盖在上面；列表变化时全部重建并清空状态（[#L136-L148](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L136-L148)、[mod.rs#L477-L480](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L477-L480)、[#L460-L462](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L460-L462)）。
7. **MyGo 可以纯用 `Fill`/`Stroke` 复刻全部六种形状**：圆 = 半径取边长一半的圆角矩形，方框 = 半径 0 的描边矩形；alpha 用 `Color.Alpha(a/255)`；`Fill`/`Stroke` 会把矩形边缘吸附到整设备像素、线宽至少 1 设备像素。VFX 必须用 `DrawOver`（在自身内容和子元素之后绘制）画在文字上方；`ZIndex` 只影响兄弟元素顺序、`PassThrough` 只影响指针命中，二者都不改变“相对文字”的绘制前后（[paint.go#L1665-L1704](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/paint.go)、[element.go#L2235-L2238](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/element.go)）。

## 2. 证据

### 2.1 参数注入与帧内调用顺序

- `CursorSettings` 含 8 个 VFX 字段：`vfx_mode`、`vfx_opacity`、`vfx_particle_lifetime`、`vfx_particle_highlight_lifetime`、`vfx_particle_density`、`vfx_particle_speed`、`vfx_particle_phase`、`vfx_particle_curl`（[mod.rs#L62-L84](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L62-L84)）。
- 每帧 `Renderer` 先 `update_cursor_destination`，再 `cursor_renderer.animate`；`draw` 在窗口/文字之后执行（总调研已核实，见 `docs/research/neovide-cursor-animation.md` 2.1.4）。
- `animate` 中：
  1. `vfx_mode` 变化 → `new_cursor_vfxs` 重建全部对象（[#L477-L480](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L477-L480)）。
  2. 计算 `cursor_width`（block + `double_width` 时乘 2）与 `cursor_dimensions`（[#L482-L487](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L482-L487)）。
  3. `center_destination = destination + cursor_dimensions*0.5`（[#L495](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L495)）。
  4. 光标形状变化 → 对每个 VFX 调 `restart(center_destination)`（[#L497-L507](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L497-L507)）。
  5. 计算 `immediate_movement`（[#L511-L513](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L511-L513)）。
  6. 在 `center_destination != (0,0)` 时，以 `vfx_base_color = cursor.background(...)` 调每个 VFX 的 `update`（[#L547-L565](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L547-L565)）。
- `update_cursor_destination` 在 `(window_id, grid_position)` 变化时对所有 VFX 调 `cursor_jumped(self.destination)`（[#L378-L383](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L378-L383)）。注意传入的是**左上角** `destination`，但 `PointHighlight::update` 下一帧就会把中心覆盖为 `center_destination`，所以该参数只对“重置计时”有意义。
- `draw` 先画光标背景、再在裁剪区内重绘被覆盖字符，最后按列表顺序 `for vfx in cursor_vfxs.iter() { vfx.render(...) }`（[#L390-L463](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L390-L463)）。所以 VFX 在 z 序上**高于文字**，“particles behind the cursor”只是空间上拖在后面的意思。

### 2.2 粒子拖尾 `railgun` / `torpedo` / `pixiedust`

#### 2.2.1 生成条件与数量

`ParticleTrail::update`（[cursor_vfx.rs#L284-L387](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L284-L387)）：

```text
if current_center != previous_center:
    if not immediate_movement:
        travel = current_center - previous_center
        d = |travel|
        f = (d / cell_height) * density + count_reminder
        n = floor(f)                       # f as usize；负值饱和为 0
        count_reminder = f - n
        spawn n particles
    previous_center = current_center
```

- `cell_height` 是 `cursor_dimensions.height`（= 网格格高；宽字符 block 只改 `cursor_width`，不改高度）。
- `count_reminder` 只在 `ParticleTrail::restart`（光标形状变化）时清零（[#L389](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L389)）；`cursor_jumped` 对拖尾是空实现（[#L391](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L391)），滚动也不清零。
- 慢速移动时 `n` 常为 0、余数累积，跨帧凑够 1 才生成一个粒子；一次大跳会在一帧内生成 `floor(d/cell_height*density)` 个粒子（例如 100 格 × 0.7 ≈ 70 个）。
- 每个粒子的 `t = (i+1)/n`，`i ∈ [0,n)`，因此 `t ∈ (0,1]`。

#### 2.2.2 三种模式的生成公式

对每个 `i`（[#L329-L378](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L329-L378)）：

**railgun**（[#L332-L340](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L332-L340)、[#L353-L355](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L353-L355)、[#L363-L364](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L363-L364)）：

```text
u         = t / π * phase * (d / cell_height)
speed     = (sin(u), cos(u)) * 2 * speed_param
pos       = previous_center + travel * t
rot_speed = π * curl                      # 同一批所有粒子相同
```

`speed` 大小恒为 `2*speed_param`（默认 20 px/s），方向沿 `sin/cos` 摆动；`phase` 控制摆动相位随“走过的格数”变化，从而让整条拖尾呈波形。

**torpedo**（[#L341-L345](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L341-L345)、[#L356-L361](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L356-L361)、[#L365-L369](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L365-L369)）：

```text
dir       = normalize(rand_unit() - normalize(travel) * 1.5)
speed     = dir * speed_param
pos       = previous_center + travel * rand01() + (0, cell_height*0.5)
rot_speed = (rand01()-0.5) * (π/2) * curl
```

`1.5×反向运动方向`让粒子整体向后喷；`+0.5*cell_height`（y 向下）把出生点从格中心移到格底。

**pixiedust**（[#L346-L350](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L346-L350)、[#L356-L361](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L356-L361)）：

```text
b         = rand_unit()
dir       = (b.x * 0.5, 0.4 + |b.y|)      # y 恒正 = 向下
speed     = dir * 3 * speed_param
pos       = previous_center + travel * rand01() + (0, cell_height*0.5)
rot_speed = (rand01()-0.5) * (π/2) * curl
```

`dir` 的模长在 `[0.4, ~1.4]`，所以速度约 `[1.2, 4.2]*speed_param`，主要落向下方，像飘落的尘。

**共同点**：粒子颜色一律 `base_color`（光标背景色），寿命 `t * particle_lifetime`（[#L372-L378](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L372-L378)）。随机数用固定种子的 PCG64（`state=0x853C49E6748FEA9B`, `inc=…`），`rand_dir` 产生 `[-1,1)` 的未归一化向量再 `normalize`（[#L440-L497](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L440-L497)）。

#### 2.2.3 逐帧积分、旋转与死亡清理

每帧先把所有存活粒子 `lifetime -= dt`，`<= 0` 的用“与末尾交换再 pop”删除（顺序不保留）（[#L294-L304](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L294-L304)、[#L277-L281](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L277-L281)）；随后 `pos += speed*dt`、`speed = rotate(speed, rot_speed*dt)`（[#L306-L311](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L306-L311)、[#L499-L504](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L499-L504)）。`update` 返回 `!particles.is_empty()`，只要还有粒子就继续请求动画帧（[#L385-L386](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L385-L386)）。

注意：源码没有粒子数量上限（`Vec` 无界），也没有“生成前先裁剪”的逻辑；唯一上界来自寿命与生成速率。

#### 2.2.4 绘制：形状、尺寸、alpha 与顺序

`ParticleTrail::render`（[#L393-L436](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L393-L436)）：

- `railgun`/`torpedo`：`Style::Stroke`，线宽 `cell_height*0.2`；每个粒子直径 `cell_width*0.5*lifetime_frac`，随剩余寿命线性缩小，画**空心圆**（`draw_oval`）。
- `pixiedust`：画**实心方块**（`draw_rect`），边长恒为 `cell_width*0.2`，不随寿命缩小。
- `lifetime_frac = particle.lifetime / settings.vfx_particle_lifetime`；`alpha = u8(lifetime_frac * vfx_opacity)`（截断；Rust 浮点转 int 越界饱和），颜色 `ARGB(alpha, base.r, base.g, base.b)`。
- `BlendMode::SrcOver`；按 `self.particles.iter()` 顺序逐粒子绘制，不做排序。
- 同一时刻只会有一种拖尾对象负责自己的粒子；多个拖尾对象之间按 `VfxModeList` 顺序绘制（见 2.4）。

### 2.3 到位高亮 `sonicboom` / `ripple` / `wireframe`

`PointHighlight`（[cursor_vfx.rs#L150-L236](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L150-L236)）：

**状态推进**（[#L162-L179](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L162-L179)）：

```text
center_position = current_center                    # 每帧覆盖
if highlight_lifetime > 0:
    t = min(1, t + dt / highlight_lifetime)
else:
    t = 1.0
return t < 1.0
```

**重启条件**：

1. `cursor_jumped(position)` → `restart`（grid 位置或所在窗口变化时），`t=0`、`center=position`（[#L181-L186](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L181-L186)、[mod.rs#L378-L383](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L378-L383)）。
2. 光标形状变化 → `restart(center_destination)`（[mod.rs#L497-L507](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L497-L507)）。
3. `vfx_mode` 变化 → 新建对象，`t` 初始 0。

滚动、窗口平移不改变 grid 位置，因此**不会**触发 `cursor_jumped`，高亮不会重启；但平滑滚动会让 `center_destination` 每帧变化，`ParticleTrail` 只比较自己的 `previous_center`，因此滚动过程中**仍会生成粒子**（`scroll_delta` 只用于弹簧的 `jumped` 判定，VFX 拿不到它）。这与光标“吸附/弹簧”无关：高亮在目标格变化时立刻触发，而不是等弹簧到位。

**绘制**（[#L188-L236](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L188-L236)）：

```text
if |t-1| < EPSILON: return            # t≈1 完全不画
base = cursor.background(...)         # 光标背景色
alpha = u8(ease_in_quad_select(opacity, 0, t)) = u8(opacity * (1 - t*t))
d = 3.0 * cell_height * t             # 源码变量名 radius，实际是直径
rect = centered square of side d at center_position

sonicboom: draw_oval(rect) filled
ripple:    draw_oval(rect) Stroke, width = cell_height*0.2
wireframe: draw_rect(rect) Stroke, width = cell_height*0.2
```

因此高亮在 `highlight_lifetime` 内：直径从 0 线性长到 `3*cell_height`（真实半径到 `1.5*cell_height`），alpha 从 `opacity` 二次淡出到 0。`ease_in_quad(t)=t²`，`ease(f,start,end,t)=lerp(start,end,f(t))`（[animation_utils.rs#L8](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/animation_utils.rs#L8)、[#L51-L55](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/animation_utils.rs#L51-L55)）。

**`highlight_lifetime = 0` 的实际行为**：`t` 直接置 1 → `update` 返回 false；`render` 因 `|t-1| < EPSILON` 直接返回。**结果是什么都不画**，不是文档说的“回退到 `particle_lifetime`”（[#L173-L177](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L173-L177)、[#L195-L197](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L195-L197)）。文档见 [configuration.md#L1460-L1464](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1460-L1464)。

### 2.4 多特效（`VfxModeList`）语义

- 解析：`vfx_mode` 可以是单个字符串或字符串数组；空字符串映射 `Disabled`；未知名字记录 error 并保留 `Disabled`（[#L65-L108](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L65-L108)）。
- 构建：`new_cursor_vfxs` 按列表顺序把每个非 `Disabled` 项映射成一个独立对象并 `collect`；顺序保留，重复项允许（[#L136-L148](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L136-L148)）。
- 状态：每个对象持有自己的粒子表、RNG、`previous_dest`、`count_reminder`、`t`；**不共享粒子列表**。所有对象共享同一份 `CursorSettings` 与同一个 `base_color`，因此**没有逐效果参数**（只能靠列表组合选择效果，不能给 railgun 与 torpedo 设不同 density）。
- 渲染：`draw` 末尾 `for vfx in self.cursor_vfxs.iter()`，即列表顺序；后出现的效果盖在先出现的之上（[mod.rs#L460-L462](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L460-L462)）。
- 重配置：`vfx_mode != previous_vfx_mode` 时重建全部对象，旧粒子与进行中的高亮全部丢弃（[mod.rs#L477-L480](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L477-L480)）。
- RNG 注意：每个 `ParticleTrail::new` 都用同一固定种子；多拖尾同时启用时序列起点相同，但因为每种模式每帧的随机调用次数不同，流会分叉。移植时可安全改为共享 RNG 或每对象独立种子，视觉无本质差异。

### 2.5 参数默认值、合法范围与文档/源码差异

默认值来自 `CursorSettings::default()`（[mod.rs#L86-L108](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L86-L108)）；配置名为 `neovide_cursor_<字段>`。

| 配置项 | 默认值 | 作用范围 | 源码 | 官方文档 |
|---|---|---|---|---|
| `neovide_cursor_vfx_mode` | 空列表（无特效） | 全部 | [mod.rs#L98](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L98) | [L1297-L1420](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1297-L1420) |
| `neovide_cursor_vfx_opacity` | `200.0` | 全部（alpha 0–255 量级） | [mod.rs#L99](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L99) | [L1426-L1440](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1426-L1440) |
| `neovide_cursor_vfx_particle_lifetime` | `0.5` | 三种拖尾（也是 alpha 归一化分母） | [mod.rs#L100](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L100) | [L1442-L1464](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1442-L1464) |
| `neovide_cursor_vfx_particle_highlight_lifetime` | `0.2` | 三种高亮 | [mod.rs#L101](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L101) | [L1442-L1464](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1442-L1464) |
| `neovide_cursor_vfx_particle_density` | `0.7` | 三种拖尾（每移动 1 格高的粒子数） | [mod.rs#L102](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L102) | [L1466-L1481](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1466-L1481) |
| `neovide_cursor_vfx_particle_speed` | `10.0` | 三种拖尾（像素/秒） | [mod.rs#L103](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L103) | [L1483-L1497](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1483-L1497) |
| `neovide_cursor_vfx_particle_phase` | `1.5` | **仅 railgun** | [mod.rs#L104](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L104) | [L1499-L1516](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1499-L1516) |
| `neovide_cursor_vfx_particle_curl` | `1.0` | **railgun + torpedo + pixiedust** | [mod.rs#L105](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L105) | [L1518-L1535](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1518-L1535) |

**合法范围**：源码对所有 f32 参数**不做任何 clamp 或校验**，只按类型解析（[from_value.rs#L12-L24](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/settings/from_value.rs#L12-L24)）。

**文档与源码不一致处**：

1. `highlight_lifetime = 0`：文档说“回退到 `particle_lifetime`”，源码实际是**不显示高亮**（见 2.3）。
2. `particle_curl`：文档写“Only for the `railgun` vfx mode”，源码把它用于 `torpedo`/`pixiedust` 的 `rotation_speed`（[#L365-L369](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L365-L369)）；`particle_phase` 才是真正仅 railgun。
3. 章节开头说粒子“behind the cursor”，z 序实际在文字与光标之上（见 2.1）。
4. `vfx_opacity` 文档称“transparency”，源码是 alpha（数值越大越不透明），且默认 `200/255`。
5. `particle_lifetime <= 0`：源码 `render` 用它做分母（`particle.lifetime / lifetime`），会得到 `±Inf/NaN`，再转 u8 饱和/0；没有防护。移植时应把 `<=0` 视为“关闭拖尾”。

**建议移植时的健全范围**（非 Neovide 原值，仅防呆）：opacity `[0,255]`；particle_lifetime `[0.05,2]`；highlight_lifetime `[0,1]`（0 = 关闭）；density `[0,5]`；speed `[0,100]`；phase `[0,10]`；curl `[0,10]`。设置项按 map 决策 3 先只暴露启用/模式，粒子参数用内部常量。

### 2.6 映射到 MyGo Painter

#### 2.6.1 坐标与可用的绘制原语

- MyGo 坐标是 DIP，y 向下，与 Neovide 的像素坐标同向；`Painter.Scale()` 给出设备像素比（[glyphs.go#L255](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/glyphs.go)）。
- 可用原语（`/Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0`）：
  - `p.Fill(r Rect, c Color, radius float32)` — 圆角矩形填充（[paint.go#L1665-L1668](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/paint.go)）。
  - `p.FillRadii(r Rect, radii [4]float32, c Color)` — 四角独立半径（[paint.go#L1670-L1674](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/paint.go)）。
  - `p.Stroke(r Rect, c Color, radius, width float32)` — 描边圆角矩形，**线宽画在矩形内侧**（[paint.go#L1700-L1704](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/paint.go)）。
  - `p.Clip(r Rect, radius float32, fn func())` — 裁剪（[paint.go#L1890-L1897](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/paint.go)）。
  - `p.FillPath(path, c)` / `p.StrokePath(path, width, c)` — 任意路径填充/描边（[path.go#L1006-L1012](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/path.go)、[#L1030-L1034](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/path.go)）。
  - `Path.Circle(cx, cy, r)` — 追加一个贝塞尔近似的圆（[path.go#L283-L320](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/path.go)）。
  - `Color.Alpha(a float32)` — 把当前 alpha 再乘 `a`（0–1）（[color.go#L92-L96](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/color.go)）。
- **没有专门的 `Circle` Painter API**；圆有两种画法：`Fill/Stroke` 的 `radius = 边长/2`（圆角矩形退化为圆/椭圆），或 `Path.Circle + FillPath/StrokePath`（真圆，但走路径掩码）。

#### 2.6.2 六种形状的映射

设光标中心 `C`，`h = cell_height`，`w = cell_width`，`a` 为 0–255 的 Neovide alpha。

| 效果 | Neovide 形状/尺寸 | MyGo 画法（推荐） |
|---|---|---|
| railgun 粒子 | 空心圆，直径 `0.5*w*frac`，描边 `0.2*h` | `p.Stroke(squareRect(C, d), col, d/2, 0.2*h)`；`d = 0.5*w*frac` |
| torpedo 粒子 | 同上 | 同上 |
| pixiedust 粒子 | 实心方块，边长 `0.2*w` | `p.Fill(squareRect(C, d), col, 0)`；`d = 0.2*w` |
| sonicboom | 实心圆，直径 `3*h*t` | `p.Fill(squareRect(C, d), col, d/2)`（或 `Path.Circle(d/2)+FillPath`） |
| ripple | 空心圆，直径 `3*h*t`，描边 `0.2*h` | `p.Stroke(squareRect(C, d), col, d/2, 0.2*h)` |
| wireframe | 空心正方形，边长 `3*h*t`，描边 `0.2*h` | `p.Stroke(squareRect(C, d), col, 0, 0.2*h)` |

其中 `squareRect(C,d) = Rect{X:C.x-d/2, Y:C.y-d/2, W:d, H:d}`。`Fill/FillRadii/Stroke` 的 `radius` 是 DIP，`radius=d/2` 时矩形退化为圆（非 macOS 为真圆；macOS 的 `continuousCorners` 会略呈超椭圆，[paint.go#L71-L74](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/paint.go)）。若要求严格圆，用 `Path.Circle`。

`Stroke` 的线宽画在矩形**内侧**，所以外径恒等于矩形边长；Neovide/Skia 的描边以路径为中心线，外径为 `d+width`。两者相差一个线宽，按 map 决策 11“不追求逐像素一致”可接受；若要更接近，可把矩形扩 `width`。

#### 2.6.3 1px 线宽与设备像素吸附

- `p.Fill`/`p.Stroke` 内部走 `p.snap(r)`：把四条边分别 `round(坐标 * scale)` 到整**设备像素**（[paint.go#L192-L201](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/paint.go)、[#L602-L612](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/paint.go)）。因此：
  - 粒子/线框会以设备像素为格抖动，但边缘清晰、无半透明模糊。
  - 子像素尺寸（例如 `0.2*w*scale < 1`）可能被 round 成 0 宽；建议渲染前把 `d` 与线宽钳到 `>= 1/scale`（DIP），或对很小的粒子改用 `FillPath`（路径掩码带抗锯齿，不做矩形吸附）。
- `p.Stroke` 的线宽经 `p.borders`：`max(round(width*scale), 1)` 设备像素，非零线宽**至少 1 设备像素**（[paint.go#L593-L600](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/paint.go)）。所以“1px 线”应写成 `width = 1/p.Scale()` DIP；更粗的 `0.2*h` 会自然吸附为整数设备像素。
- `StrokePath` 的 `width` 是 DIP，内部乘 `scale` 后做路径掩码描边，带抗锯齿、无“至少 1px”钳制（[path.go#L1030-L1034](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/path.go)）。要清晰 1 设备像素线：`width = 1/scale`，并把中心线对齐到半像素（`x*scale = k+0.5`）。高亮是扩张动画，抗锯齿可接受，可直接用 `Fill/Stroke`。
- Neovide 自身对光标使用 `snapped_corner` 做小数相位对齐（[mod.rs#L579-L582](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L579-L582)），但 VFX 粒子本身**不做**吸附；MyGo 的吸附是 `Fill/Stroke` 自带行为，属于移植差异，可接受。

#### 2.6.4 alpha 与合成

- Neovide alpha 是 0–255 的 `u8`；MyGo 用 float 0–1。转换：`col := base.Alpha(float32(a)/255)`，或 `ui.RGBA(base.R, base.G, base.B, float32(a)/255)`（[color.go#L26-L29](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/color.go)、[#L82-L96](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/color.go)）。
- MyGo 的绘制操作默认 source-over 合成（`scene.Op`），与 Neovide 的 `BlendMode::SrcOver` 一致。按“先文字、后 VFX”的顺序绘制即自然叠在文字上。
- 粒子 alpha：`a = clamp(frac*opacity, 0, 255)`；高亮 alpha：`a = clamp(opacity*(1-t*t), 0, 255)`。注意 `Color.Alpha` 是**乘**在已有 alpha 上，`base` 若不透明（A=255）则结果就是目标 alpha。

#### 2.6.5 画在文字上方：`DrawOver` / `ZIndex` / `PassThrough`

- `Element.Draw(fn)` 在元素自身背景之后、子元素之前绘制；`Element.DrawOver(fn)` 在自身内容与所有子元素**之后**绘制（[element.go#L2233-L2238](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/element.go)）。内部 `paintAfterFn` 在 `p.element` 的子元素循环结束后调用（[paint.go#L509-L511](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/paint.go)、[repaint.go#L38-L48](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/repaint.go)）。
- 结论：**把全部 VFX 渲染放进终端内容元素的 `DrawOver` 回调**，即可保证位于该元素的所有字形/单元格之上；回调会在该元素的 clip/transform 内执行，适合随视口裁剪。
- `ZIndex(z)` 只在该元素的**兄弟**之间排序绘制（[zindex.go#L49-L58](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/zindex.go)、[api_gen.go#L8860-L8907](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/api_gen.go)）；它能用于“专门放一个绝对定位的 VFX 覆盖层并置于文字元素之上”，但仍受父元素裁剪，且不改变元素内部前后关系。
- `PassThrough()` 只让指针事件穿透到下层，**与绘制顺序无关**（[element.go#L2168-L2170](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/element.go)、[api_gen.go#L6929-L6931](file:///Users/mslxl/go/pkg/mod/github.com/egoist/mygo@v0.10.0/ui/api_gen.go)）。若用独立覆盖层，应加 `PassThrough()` 以免挡住终端点击/滚动；用 `DrawOver` 则无需。
- `DrawOver`/`Draw` 的回调“每帧可能运行多次”（局部重绘），所以回调必须**只读状态、纯绘制**；粒子/高亮的更新放在动画 tick 里，不在绘制回调里推进。

### 2.7 性能上限建议

Neovide 本身没有上限；下表是移植到 Natcatty（尤其手机）时的建议值，不是 Neovide 原值。

估算：稳态粒子数 ≈ `生成速率 × 平均寿命 ≈ (v_cells_per_sec * density) * (lifetime/2)`。默认 `density=0.7`、`lifetime=0.5` 时 ≈ `0.175*v`；`v=20 格/秒` 仅约 3.5 个。真正的峰值来自**单帧大跳**：一次跨 `Δ` 格的跳变会生成 `floor(Δ*0.7)` 个粒子（`Δ=100` → 70 个），且最长寿命 0.5s。

建议：

- **单光标**：每光标最多 **64** 个粒子（桌面）、**24** 个（手机低端）；新增生成前若已达上限则丢弃本帧多余粒子（不要驱逐存活粒子，避免闪烁）。
- **单帧新增**：每光标每帧最多 **32** 个（大跳时截断，`count_reminder` 归零或按比例衰减），防止一帧突发几十个 draw op。
- **全局预算**：同一帧所有终端光标合计 **256**（桌面）/ **96**（手机）；多分屏/多 tab 同时动画时，按窗格数线性缩小每光标配额，或对后渲染的窗格降密度。
- **低端手机降级**：默认 VFX `none`（map 决策 1）；启用时只建议 `pixiedust`（单个 `Fill` 矩形，最便宜），限制 24 个；`railgun`/`torpedo` 的 `Stroke` 圆环成本更高，可进一步降到 16。尊重 `Preferences().ReduceMotion`：开启时全部吸附且不生成 VFX。
- **绘制成本**：每个粒子/高亮 = 1 个 `scene.Op`，GPU 批量提交；`Fill`/`Stroke`（圆角矩形）比 `StrokePath`（路径掩码/图集）便宜。优先圆角矩形法画圆。
- **高 DPI**：`Fill`/`Stroke` 的吸附与线宽以设备像素计；上限按“物理像素面积”而非 DIP 估算，2×/3× 屏上同样粒子数的填充率更高，手机可再减半。

## 3. 可实施伪代码 / 状态机

以下与 Neovide 语义一一对应，可直接翻译成 Go。坐标单位为 DIP；`cellW/cellH` 为单元格尺寸。

### 3.1 数据结构

```go
type VfxKind int
const (
    Railgun VfxKind = iota
    Torpedo
    PixieDust
    SonicBoom
    Ripple
    Wireframe
)

type Particle struct {
    pos, speed Point
    rotSpeed   float32
    life       float32
    color      ui.Color
}

type Trail struct {
    kind       VfxKind            // Railgun/Torpedo/PixieDust
    particles  []Particle
    prevDest   Point
    reminder   float32
    rng        *RNG
}

type Highlight struct {
    kind   VfxKind                // SonicBoom/Ripple/Wireframe
    t      float32
    center Point
}

type Vfx struct {                 // 每个光标一份
    modes      []VfxKind          // 渲染顺序
    trails     []*Trail
    highlights []*Highlight
}
```

### 3.2 每帧状态机

```go
// cursorCenter = target cell center (destination + size/2)
// cursorSize   = (cursorWidth, cellH)
func (v *Vfx) Update(s Settings, base ui.Color, center Point, cellW, cellH float32,
                     immediate bool, dt float32) (animating bool) {

    // 1) 粒子拖尾
    for _, t := range v.trails {
        // 死亡清理（swap-remove）
        for i := 0; i < len(t.particles); {
            t.particles[i].life -= dt
            if t.particles[i].life <= 0 {
                t.particles[i] = t.particles[len(t.particles)-1]
                t.particles = t.particles[:len(t.particles)-1]
            } else { i++ }
        }
        // 积分
        for i := range t.particles {
            p := &t.particles[i]
            p.pos = p.pos.Add(p.speed.Scale(dt))
            p.speed = rotate(p.speed, p.rotSpeed*dt)
        }
        // 生成
        if !pointsEqual(center, t.prevDest) {
            if !immediate {
                travel := center.Sub(t.prevDest)
                d := travel.Len()
                f := (d/cellH)*s.Density + t.reminder
                n := int(max(f, 0))
                t.reminder = f - float32(n)
                prev := t.prevDest
                for i := 0; i < n; i++ {
                    u := float32(i+1) / float32(n)
                    pos, speed, rot := spawn(t.kind, u, prev, travel, d, cellH, cellW, s, t.rng)
                    t.particles = append(t.particles, Particle{
                        pos: pos, speed: speed, rotSpeed: rot,
                        life: u * s.ParticleLifetime, color: base,
                    })
                }
            }
            t.prevDest = center
        }
        if len(t.particles) > 0 { animating = true }
    }

    // 2) 到位高亮
    for _, h := range v.highlights {
        h.center = center
        if s.HighlightLifetime > 0 {
            h.t = min(1, h.t + dt/s.HighlightLifetime)
        } else {
            h.t = 1
        }
        if h.t < 1 { animating = true }
    }
    return animating
}

func spawn(kind VfxKind, u float32, prev, travel Point, d, cellH, cellW float32,
           s Settings, rng *RNG) (Point, Point, float32) {

    switch kind {
    case Railgun:
        phase := u / math.Pi * s.Phase * (d / cellH)
        speed := Point{float32(math.Sin(float64(phase))), float32(math.Cos(float64(phase)))}.
            Scale(2 * s.Speed)
        pos := prev.Add(travel.Scale(u))
        return pos, speed, math.Pi * s.Curl

    case Torpedo:
        dir := rng.Unit().Sub(travel.Unit().Scale(1.5)).Unit()
        pos := prev.Add(travel.Scale(rng.Float())).
            Add(Point{0, cellH * 0.5})
        return pos, dir.Scale(s.Speed), (rng.Float()-0.5) * (math.Pi/2) * s.Curl

    case PixieDust:
        b := rng.Unit()
        dir := Point{b.X*0.5, 0.4 + abs(b.Y)}
        pos := prev.Add(travel.Scale(rng.Float())).
            Add(Point{0, cellH * 0.5})
        return pos, dir.Scale(3 * s.Speed),
            (rng.Float()-0.5) * (math.Pi/2) * s.Curl
    }
    panic("not a trail")
}
```

### 3.3 重启

```go
// 光标形状变化：对所有 VFX
func (v *Vfx) Restart(center Point) {
    for _, t := range v.trails { t.reminder = 0 }
    for _, h := range v.highlights { h.t = 0; h.center = center }
}

// grid 位置或所在窗口变化：cursor_jumped
func (v *Vfx) CursorJumped(center Point) {
    // 拖尾无操作
    for _, h := range v.highlights { h.t = 0; h.center = center }
}
```

`vfx_mode` 列表变化：整体丢弃并按新列表重建（`t=0`）。

### 3.4 渲染（放进终端内容元素的 `DrawOver`）

```go
terminalContent.DrawOver(func(p *ui.Painter, r ui.Rect) {
    // 可选：裁剪到视口
    p.Clip(viewport, 0, func() {
        for _, t := range v.trails {
            for _, pt := range t.particles {
                frac := clamp01(pt.life / s.ParticleLifetime)
                a := clampU8(frac * s.Opacity)
                c := pt.color.Alpha(float32(a) / 255)
                d := float32(0)
                switch t.kind {
                case Railgun, Torpedo:
                    d = cellW * 0.5 * frac
                    d = max(d, 1/p.Scale())          // 防止 round 成 0
                    p.Stroke(squareRect(pt.pos, d), c, d/2, cellH*0.2)
                case PixieDust:
                    d = max(cellW*0.2, 1/p.Scale())
                    p.Fill(squareRect(pt.pos, d), c, 0)
                }
            }
        }
        for _, h := range v.highlights {
            if abs(h.t-1) < 1e-6 { continue }
            a := clampU8(s.Opacity * (1 - h.t*h.t))
            c := base.Alpha(float32(a) / 255)
            d := max(3*cellH*h.t, 1/p.Scale())
            switch h.kind {
            case SonicBoom:  p.Fill(squareRect(h.center, d), c, d/2)
            case Ripple:     p.Stroke(squareRect(h.center, d), c, d/2, cellH*0.2)
            case Wireframe:  p.Stroke(squareRect(h.center, d), c, 0, cellH*0.2)
            }
        }
    })
})
```

要点：

- 更新（`Update`）在动画 tick 中做，`DrawOver` 里只读状态、只画；MyGo 可能重复调用绘制回调。
- 渲染顺序 = `modes`/对象顺序；高亮与拖尾都按该顺序，后画的在上。
- 若坚持真圆，把 `Fill/Stroke(squareRect, c, d/2)` 换成 `Path.Circle(pos.X,pos.Y,d/2)+FillPath/StrokePath`；成本更高，低端设备不建议。
- 设备像素吸附由 `Fill/Stroke` 自动完成；`d` 与线宽都要钳到 `>= 1/Scale()`。

## 4. 移植到 Natcatty 的注意点

1. **中心点用目标中心**：与位置弹簧 ticket 对齐——VFX 取 `cursor.targetCenter`，不是弹簧实时角点；高亮因此会在光标还在飞行时先出现在目标格。
2. **粒子上限与预算**必须在 `Update` 内实现；Neovide 无上限，但手机/多分屏需要（见 2.7）。
3. **`immediate_movement`**（ReduceMotion / 关闭插入动画 / 大跳吸附）时禁止粒子生成；高亮可保留也可按 `ReduceMotion` 一并关闭（map 要求 ReduceMotion 全部吸附，建议 VFX 也关闭）。
4. **alpha 用 float**：Neovide 的 `u8` 截断改为 `clamp` 后 `/255`，避免 `Inf/NaN`。
5. **`highlight_lifetime=0` 按源码解释为关闭**，不要照抄文档的“回退”描述。
6. **`curl` 影响 torpedo/pixiedust**，不要按文档只给 railgun。
7. **设备像素差异**：MyGo 的 `Fill/Stroke` 会吸附矩形边缘、线宽至少 1 设备像素；可接受，但要在 2×/3× 屏上实测细线是否过粗。
8. 不改 MyGo 上游；所有绘制都在公共 `Painter` API 内完成（CLAUDE.md 要求）。

## 5. 未能验证 / 需要注意

- 本报告基于 `ee4fbb2c…` 的 `main`；Neovide 迭代快，行号/默认值可能随版本变化，引用务必带 SHA。
- MyGo 以 `v0.10.0` 模块缓存为准；仓库实际从 `third_party/mygo` submodule 构建（`go.mod` 的 `replace`），本 worktree 未检出该 submodule。实现前应在已检出的 submodule 上复核 `Fill`/`Stroke`/`Clip`/`DrawOver`/`Color.Alpha` 的行号与签名；若 submodule 版本与 v0.10.0 有差异，以 submodule 为准。
- 未逐帧对比 Neovide 的 Skia 描边（中心线）与 MyGo `Stroke`（内侧边）在视觉上的差异；这是已知且有意的近似。
- `rand_dir` 在 `x=y=0` 时 `normalize` 会产生 NaN（极低概率），Neovide 未防护；移植时 `Unit()` 应对零向量做兜底。
- 官方文档 `configuration.md` 的 `highlight_lifetime=0` 与 `particle_curl` 两处描述与源码不符，以源码为准（见 2.5）。
