# Neovide 光标动画实现调研

Status: research
Date: 2026-12-01
Scope: 只核实 Neovide（`neovide/neovide`，Rust + Skia/OpenGL 的 Neovim GUI）的**光标**相关实现：位置插值、拖尾、粒子特效、闪烁、形状与取整、多网格与宽字符、配置项、帧驱动与性能取舍。结论全部来自固定 commit 的一手源码与官方文档；不引用二手博客。Neovim 侧的 grid 光标事件以 Neovim `v0.11.4` 的 `runtime/doc/ui.txt` 为准。

Sources verified against （2026-12-01 查询/克隆）:

- `neovide/neovide` `main` @ `ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0`（commit 时间 2026-11-30 22:23:46 +0100，提交标题 `fix: make startup message capture opt-in (#3660)`）。通过 `git clone --depth 1 https://github.com/neovide/neovide` 取得，`git rev-parse HEAD` 与 `git describe --tags --always`（`nightly`）均已核对。
- 同一 SHA 的官方文档源：`website/docs/configuration.md`（光标设置章节从 L1122 开始）。
- `neovim/neovim` tag `v0.11.4`，peeled commit `cec0ecabd8f47ff81dcb52e8fc9003e365563a84`（`git ls-remote` 解析），`runtime/doc/ui.txt`。tag 对象自身为 `645320e2ead8d36d1b4fce7cd6d6a394ea95a726`，报告引用均用 peeled commit。
- 下文所有 Neovide 行号均以 `ee4fbb2c…` 为准；所有 Neovim 行号均以 `cec0ecab…` 为准。

## 1. 结论

1. **位置动画不是“缓动曲线 + 归一化进度”，而是 4 个角各自两条“临界阻尼弹簧”（critically damped spring）的解析积分。** 每个角持有 `animation_x` / `animation_y` 两条 `CriticallyDampedSpringAnimation`，`omega = 4 / animation_length`，使偏移量在 `animation_length` 秒内衰减到 2% 容差；当偏移 `< 0.01px` 或 `animation_length <= dt` 时直接吸附。核心函数是 `Corner::update`（[cursor_renderer/mod.rs#L136-L171](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L136-L171)）和 `CriticallyDampedSpringAnimation::update`（[animation_utils.rs#L75-L108](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/animation_utils.rs#L75-L108)）。`ease_*` 系列函数只用于窗口/滚动位置和粒子透明度，不参与光标位置插值。
2. **`cursor_trail_size` 不是粒子拖尾，而是“光标矩形前后角的时间差”。** 每个角按它与运动方向的对齐度，在 `leading = animation_length * (1 - trail_size)` 与 `trailing = animation_length` 之间插值：越靠前的角动画越短、越先到位，后面的角仍按完整时长跟随，于是矩形在运动中被拉伸。见 `Corner::jump`（[cursor_renderer/mod.rs#L173-L193](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L173-L193)）与对齐度计算（[#L206-L223](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L206-L223)）。
3. **粒子拖尾（railgun / torpedo / pixiedust）是按“本帧光标移动距离”生成粒子，不是位置历史采样。** 粒子数 = `(travel_distance / cell_height) * density + 余数`，在上一帧目标点到当前目标点的线段上生成；每个粒子有速度、旋转速度、寿命，逐帧 `pos += speed * dt` 并到期删除。见 `ParticleTrail::update`（[cursor_vfx.rs#L285-L387](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L285-L387)）。
4. **闪烁由 Neovide 渲染器自己计时，Neovim 只提供参数。** Neovim 通过 `mode_info_set` / `mode_change` 给出 `blinkwait/blinkon/blinkoff`；`BlinkStatus` 用 `std::time::Instant` 维护 `Waiting → On → Off → On …` 状态机，并通过 `ShouldRender::Deadline(transition_time)` 让事件循环在切换时刻精确唤醒。见 [blink.rs#L52-L85](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/blink.rs#L52-L85)。
5. **光标最终像素坐标按单元格向整数像素对齐，宽字符只把 block 光标宽度翻倍。** `snapped_corner` 用 `destination` 的小数部分作为相位做 `round`（[#L579-L582](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L579-L582)）；`double_width` 由“下一个单元格是否为空”判定，仅当 shape 为 Block 时 `cursor_width *= 2.0`（[#L482-L487](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L482-L487)、[editor/window.rs#L263-L282](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/window.rs#L263-L282)）。
6. **动画由显示刷新率驱动，但每帧被切成不超过 1/120s 的子步做弹簧积分。** `animate()` 用 vsync 刷新率算 `dt` 并做追赶，`handle_animation_steps` 以 `MAX_ANIMATION_DT = 1/120` 拆步；超过 1000ms 的 `delta` 视为卡顿并重置为单帧。没有动画且空闲时不重绘。见 [window/application/mod.rs#L433-L483](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/application/mod.rs#L433-L483)。

## 2. 证据

### 2.1 数据流：Neovim redraw → 编辑器桥 → CursorRenderer

#### 2.1.1 Neovim 侧事件

Neovim 在 `redraw` 批次中发送 `grid_cursor_goto[grid,row,col]`：它“把 `grid` 设为当前 grid，并给出该 grid 上可见光标位置”，且**每个 redraw 批次最多发送一次**（[neovim `ui.txt#L397-L400`](https://github.com/neovim/neovim/blob/cec0ecabd8f47ff81dcb52e8fc9003e365563a84/runtime/doc/ui.txt#L397-L400)）。光标形状/闪烁参数不在这个事件里，而由全局事件给出：

- `mode_info_set[cursor_style_enabled, mode_info]`：每个 mode 的 `cursor_shape`（`block`/`horizontal`/`vertical`）、`cell_percentage`、`blinkwait/blinkon/blinkoff`、`attr_id`（高亮属性 id；`attr_id == 0` 表示前后景交换）（[`ui.txt#L173-L196`](https://github.com/neovim/neovim/blob/cec0ecabd8f47ff81dcb52e8fc9003e365563a84/runtime/doc/ui.txt#L173-L196)）。
- `mode_change[mode, mode_idx]`：`mode_idx` 索引进 `mode_info_set` 的数组（[`ui.txt#L232-L238`](https://github.com/neovim/neovim/blob/cec0ecabd8f47ff81dcb52e8fc9003e365563a84/runtime/doc/ui.txt#L232-L238)）。
- `busy_start` / `busy_stop`：要求 UI 停止/恢复绘制光标（[`ui.txt#L247-L250`](https://github.com/neovim/neovim/blob/cec0ecabd8f47ff81dcb52e8fc9003e365563a84/runtime/doc/ui.txt#L247-L250)）。
- `win_viewport[..., scroll_delta]` 的 `scroll_delta` 用于平滑滚动；同一批次里的 `grid_line` 已经属于新 viewport（[`ui.txt#L641-L658`](https://github.com/neovim/neovim/blob/cec0ecabd8f47ff81dcb52e8fc9003e365563a84/runtime/doc/ui.txt#L641-L658)）。

#### 2.1.2 桥接层解析

`src/bridge/events.rs` 把 msgpack 事件映射为 `RedrawEvent`：

- `RedrawEvent::CursorGoto { grid, row, column }` 定义在 [events.rs#L301-L310](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/bridge/events.rs#L301-L310)。
- `parse_grid_cursor_goto` 解析 `[grid_id,row,column]`，把负的行/列钳到 0（[events.rs#L863-L878](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/bridge/events.rs#L863-L878)）。
- `parse_mode_info_set` 把 `cursor_shape`、`cell_percentage`（除以 100）、`blinkwait/on/off`、`attr_id` 填入 `CursorMode`（[events.rs#L604-L633](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/bridge/events.rs#L604-L633)）。

#### 2.1.3 Editor：维护光标状态

- `grid_cursor_goto` → `Editor::set_cursor_position(grid,left,top)`：写入 `cursor.parent_window_id = grid` 与 `cursor.grid_position = (left, top)`（[editor/mod.rs#L364-L369](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/mod.rs#L364-L369)、[#L781-L825](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/mod.rs#L781-L825)）。其中还有 message 窗口的 `cursor_hack`：命令模式把光标送到 gutter 列 1 的特殊处理（[#L795-L817](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/mod.rs#L795-L817)）。
- `mode_info_set` 存为 `mode_list: Vec<CursorMode>`；`mode_change` 取对应项调 `cursor.change_mode(...)`，同时队列 `DrawCommand::ModeChanged`（[editor/mod.rs#L266-L288](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/mod.rs#L266-L288)）。
- `Cursor::change_mode` 把 shape、`style`（由 `attr_id` 在 `defined_styles` 中查 `hl_attr_define`）、`cell_percentage`、三个 blink 参数写入 `Cursor`（[editor/cursor.rs#L155-L171](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/cursor.rs#L155-L171)）。
- `busy_start/busy_stop` 直接切换 `cursor.enabled`（[editor/mod.rs#L298-L306](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/mod.rs#L298-L306)）。
- 每个 redraw 批次 `Flush` 时调用 `send_cursor_info()`：按 `parent_window_id` 找到窗口，取出光标所在单元格的字符、样式和 `double_width`，然后 `queue(DrawCommand::UpdateCursor(cursor.clone()))`（[editor/mod.rs#L308-L313](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/mod.rs#L308-L313)、[#L1300-L1312](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/mod.rs#L1300-L1312)）。
- `win_viewport` 的 `scroll_delta` 以 `WindowDrawCommand::Viewport` 下发（[editor/mod.rs#L530-L550](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/mod.rs#L530-L550)），渲染窗口用它移动 scrollback 并设置 `scroll_animation.position`（[rendered_window.rs#L866-L868](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/rendered_window.rs#L866-L868)、[#L899-L936](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/rendered_window.rs#L899-L936)）。

#### 2.1.4 Renderer：把 grid 位置变成像素目标

- `DrawCommand::UpdateCursor(new_cursor)` → `cursor_renderer.update_cursor(new_cursor)`，只是替换保存的 `Cursor`（[renderer/mod.rs#L655-L658](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/mod.rs#L655-L658)、[cursor_renderer/mod.rs#L299](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L299)）。
- 每帧 `Renderer::animate_frame` 先让各窗口 `animate`，再调用 `cursor_renderer.update_cursor_destination(grid_scale, windows)`，最后 `cursor_renderer.animate(current_mode, grid_renderer, dt)`（[renderer/mod.rs#L508-L541](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/mod.rs#L508-L541)）。
- `update_cursor_destination` 是位置来源的核心（[cursor_renderer/mod.rs#L331-L384](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L331-L384)）：
  - `grid = cursor_grid_position + window.grid_current_position`，再减去 `window.scroll_animation.position`，乘 `grid_scale` 得到像素目标；
  - 垂直方向钳制在窗口 viewport 内（`grid_current_position.y + top_margin` 到 `... + height - 1 - bottom_margin`），避免滚动时光标跑到窗口外；
  - 若窗口不存在（例如窗口尚未初始化），退化为 `cursor_grid_position_f * grid_scale`，`parent_window_id` 视为 0；
  - `scroll_delta` 同时加到每个角的 `current_position` 和 `previous_destination` 上，使光标与窗口滚动保持相对不动；
  - `motion = destination - previous_destination - scroll_delta`，任一轴 `> 0.01px` 就置 `jumped = true`；
  - 光标 grid 位置变化时对每个 VFX 调 `cursor_jumped(destination)`。
- 最终绘制在 `Renderer::draw_frame` 的所有窗口/文字之后（[renderer/mod.rs#L396-L424](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/mod.rs#L396-L424)），`cursor_renderer.draw` 再在其中绘制光标与 VFX（[cursor_renderer/mod.rs#L390-L463](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L390-L463)）。

### 2.2 位置插值算法（核心）

#### 2.2.1 四个角 + 两条弹簧

光标被抽象成 4 个角（标准矩形四角 `STANDARD_CORNERS = [(-0.5,-0.5),(0.5,-0.5),(0.5,0.5),(-0.5,0.5)]`，[cursor_renderer/mod.rs#L40](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L40)），每个 `Corner` 保存 `current_position`、`relative_position`、`previous_destination` 和 `animation_x/animation_y` 两条弹簧（[#L110-L120](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L110-L120)）。

`Corner::update` 的关键三步（[#L136-L171](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L136-L171)）：

```rust
let corner_destination = self.get_destination(destination, cursor_dimensions);
if corner_destination != self.previous_destination {
    let delta = corner_destination - self.current_position;
    self.animation_x.position = delta.x;   // 弹簧存的是“到目标的偏移”
    self.animation_y.position = delta.y;
    self.previous_destination = corner_destination;
}
...
let mut animating = self.animation_x.update(dt, self.animation_length);
animating |= self.animation_y.update(dt, self.animation_length);
self.current_position.x = corner_destination.x - self.animation_x.position;
self.current_position.y = corner_destination.y - self.animation_y.position;
```

也就是说，弹簧的 `position` 不是绝对坐标，而是**当前角相对目标角的残差**；每帧弹簧把残差衰减到 0，角坐标就逼近目标。目标变化时残差被重置为新的一跳。

#### 2.2.2 临界阻尼弹簧

`CriticallyDampedSpringAnimation::update`（[animation_utils.rs#L75-L108](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/animation_utils.rs#L75-L108)）：

- 若 `animation_length <= dt`：`reset()` 并返回 `false`，即“时长短于一帧就瞬间到位”。
- 若 `position == 0.0`：返回 `false`。
- `zeta = 1.0`（临界阻尼）；`omega = 4.0 / (zeta * animation_length)`，注释说明该系数使目标在 `animation_length` 时间内达到 2% 容差。
- 用临界阻尼谐振的解析解更新：
  ```rust
  let a = self.position;
  let b = self.position * omega + self.velocity;
  let c = (-omega * dt).exp();
  self.position = (a + b * dt) * c;
  self.velocity = c * (-a * omega - b * dt * omega + b);
  ```
- 当 `|position| < 0.01` 时 `reset()` 返回 `false`，动画结束。

所以：**不是 lerp、不是 ease 曲线、也不是逐帧速度恒定**；是带速度状态、按 `dt` 解析积分的临界阻尼弹簧。源码注释明确引用了 GDC 的 “Math In Game Development Summit” 讲座作为选型依据（[animation_utils.rs#L82-L90](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/animation_utils.rs#L82-L90)）。`animation_utils.rs` 里的 `ease_linear/ease_in_quad/.../ease_out_expo`（[#L4-L48](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/animation_utils.rs#L4-L48)）和 `lerp/ease/ease_point`（[#L51-L64](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/animation_utils.rs#L51-L64)）在这个文件里是通用工具；光标位置没有调用它们，窗口位置的 `ease_out_expo` 和粒子透明度才用。

#### 2.2.3 每个角的 `animation_length` 如何确定

`Corner::jump`（[cursor_renderer/mod.rs#L173-L193](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L173-L193)）：

- 先算 `jump_vec = (corner_destination - previous_destination) / cursor_dimensions`，单位是“单元格”。
- **短跳**：若 `|x| <= 2.001` 且 `|y| ≈ 0`（插入模式打字/连按），取 `min(animation_length, short_animation_length)`，默认 `min(0.150, 0.04) = 0.04s`。
- **其它**：`leading = animation_length * clamp(1 - trail_size, 0, 1)`，`trailing = animation_length`，再用角与运动方向的对齐度 `alignment ∈ [0,1]` 做 `lerp(trailing, leading, alignment)`。对齐度由 `corner_direction = relative_position.normalize()` 与 `travel_direction` 的点积得到，再在四个角之间归一化（[#L206-L223](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L206-L223)、[#L514-L534](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L514-L534)）。
- 结果：迎着运动方向的“前角”动画时长更短（更快到位），背面的“后角”用完整时长，矩形在运动中沿运动方向被拉长。`trail_size = 1.0` 时前角时长为 0（立即到位），后角仍 0.150s，拖尾最大化；`trail_size = 0` 时所有角同长。这正是官方文档 “front jump to the destination immediately with a maximum trail size” 的含义（[configuration.md#L1186-L1189](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1186-L1189)）。

`jumped` 只在本帧目标相对上一帧有实际位移时置位；`animate()` 在 `jumped` 时对四角调 `jump()` 重新设定时长（[#L514-L535](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L514-L535)），动画结束后 `jumped` 归零（[#L569](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L569)）。

#### 2.2.4 立即移动（关闭动画）的路径

`animate()` 计算 `immediate_movement`（[#L511-L513](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L511-L513)）：

```rust
let immediate_movement = !settings.animate_in_insert_mode && in_insert_mode
    || !settings.animate_command_line && changed_to_from_cmdline;
```

为真时 `Corner::update` 直接 `reset()` 两条弹簧、`current_position = corner_destination` 并返回 `false`（[#L152-L157](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L152-L157)）。同时 `ParticleTrail` 在该帧不生成粒子（见 2.4）。

### 2.3 光标形状、高亮、静止位置取整、宽字符与多网格

#### 2.3.1 形状

`CursorShape` 只有 `Block / Horizontal / Vertical`（[editor/cursor.rs#L10-L15](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/cursor.rs#L10-L15)），来自 `mode_info_set` 的 `cursor_shape` 字符串。`Vertical` 对应 Neovim 的竖线/beam，`Horizontal` 对应下划线。

`set_cursor_shape`（[cursor_renderer/mod.rs#L301-L329](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L301-L329)）把四个标准角映射成相对坐标：

- `Block`：`(x, y)`，x/y 都是 ±0.5。
- `Vertical`：`((x + 0.5) * cell_percentage - 0.5, y)`，把宽度压缩到单元格宽度的 `cell_percentage`。
- `Horizontal`：`(x, -((-y + 0.5) * cell_percentage - 0.5))`，翻转 y 使下划线贴在字符空间底部。

`cell_percentage` 缺省时用 `DEFAULT_CELL_PERCENTAGE = 1.0 / 8.0`（[#L38](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L38)、[#L497-L507](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L497-L507)）。

#### 2.3.2 高亮组 / 颜色

Neovim 的 `attr_id` 指向 `hl_attr_define` 定义的属性；Neovide 在 `defined_styles: HashMap<u64, Arc<Style>>` 中按 id 查找并放进 `Cursor.style`（[editor/cursor.rs#L155-L165](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/cursor.rs#L155-L165)）。颜色解析在 `Cursor::resolve_colors`（[editor/cursor.rs#L119-L138](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/cursor.rs#L119-L138)）：

- 有 `style` 时优先用 style 的 fg/bg；
- 没有显式颜色时，默认回退到“默认前景/背景交换”（块光标就是把背景设成文字前景色）；
- `cell_color_fallback = true` 时改为用光标下方单元格的已解析颜色回退，使块光标贴合该处语法高亮（官方说明见 [configuration.md#L1283-L1295](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1283-L1295)）。

光标不是单纯画一个矩形：块光标会用 `canvas.clip_path` 把光标矩形作为裁剪区，再**重新绘制被覆盖的字符**（先尝试 box-drawing 字形，否则用 shaper 的 text blob），前景色用光标前景色（[cursor_renderer/mod.rs#L431-L458](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L431-L458)）。所以块光标能正确“反色显示”下方字符。

#### 2.3.3 静止位置如何取整到单元格

绘制时不直接用弹簧的浮点角坐标，而是 `snapped_corner`（[#L579-L582](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L579-L582)）：

```rust
let fract = self.destination.fract().to_vector();
to_skia_point((self.corners[index].current_position - fract).round() + fract)
```

即先减去目标坐标的小数部分，四舍五入到整数像素，再加回该小数部分。这样：动画过程中角点落在以 `destination` 的小数相位为基准的像素格上，静止时（current == destination）四角恰好与目标像素对齐，避免半像素导致的模糊/抗锯齿抖动。`draw_rectangle` 用这四个 snapped 角构成路径（[#L584-L598](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L584-L598)）。

#### 2.3.4 宽字符（double width）

`Window::get_cursor_grid_cell` 除了返回当前格字符和样式，还检查**右边相邻格是否为空字符串**；为空则判定为 `double_width`（[editor/window.rs#L263-L282](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/window.rs#L263-L282)）。`send_cursor_info` 把它写进 `cursor.double_width`（[editor/mod.rs#L1300-L1312](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/editor/mod.rs#L1300-L1312)）。只有 **Block** 形状会因此把光标宽度翻倍（`cursor_width *= 2.0`，[cursor_renderer/mod.rs#L482-L487](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L482-L487)）；beam/underline 仍只占一个单元格宽。这类“用空单元格表示宽字符第二格”的约定来自 Neovim grid 协议。

#### 2.3.5 多网格（multigrid）

Neovide 默认开启外部 multigrid：`options.set_multigrid_external(!cmd_line_settings.no_multi_grid)`（[bridge/mod.rs#L309](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/bridge/mod.rs#L309)），可用 `--no-multigrid` / `NEOVIDE_NO_MULTIGRID` 关闭（[settings/config.rs#L87](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/settings/config.rs#L87)、[cmd_line.rs#L88-L89](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/cmd_line.rs#L88-L89)）。每个 Neovim grid 对应一个 `RenderedWindow`；光标用 `parent_window_id` 选出所在窗口，再用该窗口自己的 `grid_current_position`（窗口布局动画）和 `scroll_animation`（滚动动画）换算像素坐标，因此光标能跟随分屏、浮动窗口、平滑滚动。若窗口还没建立，`update_cursor_destination` 退化为“绝对 grid 坐标 × grid_scale”，避免光标消失（[cursor_renderer/mod.rs#L340-L368](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L340-L368)）。窗口自身位置的 `ease_out_expo` 动画和滚动的弹簧动画与光标弹簧相互独立：窗口 `position_animation_length = 0.15`、`scroll_animation_length = 0.3`（[renderer/mod.rs#L117-L142](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/mod.rs#L117-L142)）。

### 2.4 拖尾与粒子特效

需要区分两类完全不同的“拖尾”：

#### 2.4.1 `cursor_trail_size`：矩形角的时间差（位置补间的一部分）

已在 2.2.3 说明：它不是历史轨迹，也不生成额外图元，而是让同一帧内四个角用不同 `animation_length`，使矩形在运动中变形/拉长。优点是没有额外状态和粒子分配，纯粹复用位置弹簧。

#### 2.4.2 VFX 粒子拖尾：按移动距离生成粒子

`ParticleTrail`（[cursor_vfx.rs#L247-L387](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L247-L387)）不是采样位置历史，而是**按位移增量生成新粒子**：

1. 先遍历存活粒子，`lifetime -= dt`，到期删除（[#L295-L304](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L295-L304)）。
2. 存活粒子 `pos += speed * dt`，速度按 `rotation_speed * dt` 旋转（[#L307-L311](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L307-L311)）。
3. 若当前目标 `!=` 上一帧目标且**不是** `immediate_movement`：
   - `travel = current - previous`，`travel_distance = |travel|`；
   - `f_particle_count = (travel_distance / cell_height) * vfx_particle_density + count_reminder`，取整后余数留到下一帧，保证慢速移动也能累积出粒子（[#L314-L325](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L314-L325)）；
   - 在线段 `prev_p → current` 上生成粒子：`railgun` 用 `prev_p + travel * t` 均匀分布；`torpedo/pixiedust` 用 `prev_p + travel * rand + (0, cell_height*0.5)` 随机分布（[#L327-L361](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L327-L361)）；
   - 每个粒子的速度方向由模式决定：`railgun` 沿正弦/余弦摆动，`torpedo` 随机方向再减去 1.5 倍运动方向（向后喷），`pixiedust` 向下散落（[#L332-L351](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L332-L351)）；
   - 粒子寿命 `t * vfx_particle_lifetime`（越晚生成的越短），颜色取光标背景色（[#L372-L378](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L372-L378)）。
4. 返回值是“是否还有存活粒子”，只要有粒子就继续请求动画帧（[#L385-L386](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L385-L386)）。

渲染时（[#L393-L436](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L393-L436)）：`railgun/torpedo` 是描边圆（`Style::Stroke`，线宽 `cell_height * 0.2`），`pixiedust` 是小矩形；alpha 随剩余寿命线性衰减。随机数用自带 PCG（[#L440-L497](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L440-L497)），不依赖额外 crate。

`PointHighlight`（sonicboom / ripple / wireframe）不是拖尾，而是“光标到位后的一次性高亮”：（[cursor_vfx.rs#L150-L236](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L150-L236)）。`update` 把 `center_position` 设为当前目标，`t` 按 `vfx_particle_highlight_lifetime` 从 0 增到 1；`render` 以 `radius = t * 3 * cell_height` 画扩张圆/矩形，alpha 用 `ease_in_quad(vfx_opacity, 0, t)` 衰减。`cursor_jumped` 和光标形状改变都会 `restart`（[#L181-L186](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L181-L186)、[cursor_renderer/mod.rs#L497-L507](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L497-L507)）。

> 注意一处**代码与文档不一致**：官方文档说 `neovide_cursor_vfx_particle_highlight_lifetime = 0` 时回退到 `vfx_particle_lifetime`（[configuration.md#L1462-L1463](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1462-L1463)），但该 SHA 的 `PointHighlight::update` 在 `highlight_lifetime <= 0` 时直接把 `t = 1.0`（[cursor_vfx.rs#L173-L177](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L173-L177)），而 `render` 在 `t≈1` 时直接返回（[#L195-L197](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L195-L197)），实际效果是**不显示**高亮，而不是回退到 `vfx_particle_lifetime`。

#### 2.4.3 拖尾/特效如何避免遮挡文字？

**它们并不做遮挡剔除。** 光标与 VFX 都绘制在所有窗口文字之后（[renderer/mod.rs#L396-L424](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/mod.rs#L396-L424)），所以从 z 序上必然盖在文字上。采取的缓解手段是：

- `BlendMode::SrcOver` + 基于寿命的 alpha 衰减，使粒子短暂且半透明（[cursor_vfx.rs#L410-L417](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L410-L417)）；
- `railgun/torpedo` 用**描边圆**而不是实心块，减少覆盖面积（[#L402-L408](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L402-L408)）；
- 光标本体则把被覆盖的字符在裁剪区内重绘，因此块光标不会“糊掉”文字（见 2.3.2）。

如果目标是严格不遮挡文字，Neovide 当前没有做“先画粒子、再画文字”或“粒子图层在文字下方”的处理，这是可以改进的点。

### 2.5 闪烁（blink）逻辑

闪烁完全在渲染器侧实现，Neovim 只给参数：

- `BlinkState` 为 `Waiting / On / Off`（[blink.rs#L7-L12](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/blink.rs#L7-L12)），`BlinkStatus` 保存 `state`、`transition_time: Instant` 和 `current_cursor`（[#L14-L19](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/blink.rs#L14-L19)）。
- `get_delay()` 按状态取毫秒：`Waiting→blinkwait`、`Off→blinkoff`、`On→blinkon`（[#L39-L50](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/blink.rs#L39-L50)）。
- **何时重置**：每当传入的 `Cursor` 与上次不同（`PartialEq`，包含 grid 位置、shape、样式、blink 参数等），就更新 `current_cursor`；若 `blinkwait` 存在且非 0 则回到 `Waiting`，否则直接 `On`；`transition_time = now + delay`（[#L52-L62](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/blink.rs#L52-L62)）。因此光标一移动/换模式就会重新开始 `blinkwait`。
- **静态判定**：`is_static` 认为只要 `blinkoff` 或 `blinkon` 为 `0/None` 就不闪（`blinkwait == 0` 允许，见注释引用的 neovim#31687）（[#L21-L28](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/blink.rs#L21-L28)）。
- **推进**：到 `transition_time` 后按 `Waiting→On→Off→On…` 翻转，并在 `transition_time += delay` 后若仍落后于 `now` 就重置为 `now + delay`（避免卡顿后疯狂补帧）（[#L64-L84](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/blink.rs#L64-L84)）。
- **帧调度**：闪烁切换返回 `ShouldRender::Immediately`，否则返回 `ShouldRender::Deadline(transition_time)`，事件循环会在下一次切换时刻唤醒；静态光标返回 `ShouldRender::Wait`（[#L52-L85](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/blink.rs#L52-L85)）。`Renderer::prepare_frame` 直接转发 `blink_status.update_status`（[cursor_renderer/mod.rs#L386-L388](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L386-L388)）。
- **smooth_blink**：开启后不做硬切换，而是 `opacity()` 按剩余时间在 0/1 间线性过渡（[#L89-L101](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/blink.rs#L89-L101)），`should_animate()` 在 On/Off 状态让渲染器持续出帧（[#L105-L110](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/blink.rs#L105-L110)）；绘制时用该 opacity 乘 alpha（[cursor_renderer/mod.rs#L390-L397](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L390-L397)、[#L407-L413](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L407-L413)）。不开启时用 `should_render()` 决定整帧是否画光标（[#L113-L118](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/blink.rs#L113-L118)）。

### 2.6 全部 cursor 相关配置项

配置名由 `SettingGroup` 派生：`#[setting_prefix = "cursor"]` + 字段名，运行时读取 `neovide_<prefix><field>`（[cursor_renderer/mod.rs#L62-L64](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L62-L64)、[neovide-derive/src/lib.rs#L23-L26](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/neovide-derive/src/lib.rs#L23-L26)、[settings/mod.rs#L130-L133](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/settings/mod.rs#L130-L133)）。默认值以 `CursorSettings::default()`（[#L86-L108](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L86-L108)）为准；下表同时标注官方文档段落。

**A. 位置补间 / 光标本体（不是特效）**

| 配置项 | 默认值 | 含义 | 源码 | 官方文档 |
|---|---|---|---|---|
| `neovide_cursor_animation_length` | `0.150` | 光标移动动画总时长（秒）；0 关闭（弹簧因 `animation_length <= dt` 直接吸附） | [mod.rs#L90](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L90) | [L1124-L1146](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1124-L1146) |
| `neovide_cursor_short_animation_length` | `0.04` | 水平 1–2 格的短跳（打字）时长 | [mod.rs#L91](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L91) | [L1148-L1166](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1148-L1166) |
| `neovide_cursor_trail_size` | `1.0` | 前/后角动画时长差，0–1；1 = 前角立即到位、拖尾最大；**这是四边形形变，不是粒子** | [mod.rs#L94](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L94) | [L1168-L1190](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1168-L1190) |
| `neovide_cursor_animate_in_insert_mode` | `true` | 关闭后 insert 模式立即跳位 | [mod.rs#L92](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L92) | [L1201-L1224](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1201-L1224) |
| `neovide_cursor_animate_command_line` | `true` | 关闭后进出命令行窗口时立即跳位（不影响命令行内部动画） | [mod.rs#L93](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L93) | [L1226-L1247](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1226-L1247) |
| `neovide_cursor_antialiasing` | `true` | 光标四边形抗锯齿 | [mod.rs#L89](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L89) | [L1192-L1199](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1192-L1199) |
| `neovide_cursor_unfocused_outline_width` | `1/8 = 0.125` | 失焦时块光标改画空心轮廓的线宽（em）；≤0 不可见 | [mod.rs#L95](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L95) | [L1249-L1263](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1249-L1263) |
| `neovide_cursor_smooth_blink` | `false` | 开/关状态间平滑淡入淡出 | [mod.rs#L96](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L96) | [L1265-L1281](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1265-L1281) |
| `neovide_cursor_cell_color_fallback` | `false` | 高亮未定义颜色时用光标下方单元格颜色回退 | [mod.rs#L97](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L97) | [L1283-L1295](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1283-L1295) |

**B. VFX 粒子 / 高亮特效（不属于位置补间）**

| 配置项 | 默认值 | 含义 | 源码 | 官方文档 |
|---|---|---|---|---|
| `neovide_cursor_vfx_mode` | 空（`VfxModeList` 默认空 `Vec`，即无特效） | 一个字符串或数组；`railgun/torpedo/pixiedust` 为粒子拖尾，`sonicboom/ripple/wireframe` 为到位高亮 | [mod.rs#L98](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L98)、[cursor_vfx.rs#L41-L63](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L41-L63)、[#L136-L148](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L136-L148) | [L1297-L1424](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1297-L1424) |
| `neovide_cursor_vfx_opacity` | `200.0` | 粒子/高亮 alpha 上限（0–255 量级） | [mod.rs#L99](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L99) | [L1426-L1437](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1426-L1437) |
| `neovide_cursor_vfx_particle_lifetime` | `0.5` | 粒子存活秒数 | [mod.rs#L100](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L100) | [L1439-L1453](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1439-L1453) |
| `neovide_cursor_vfx_particle_highlight_lifetime` | `0.2` | sonicboom/ripple/wireframe 高亮持续秒数（0 的行为见 2.4.2 的差异说明） | [mod.rs#L101](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L101) | [L1439-L1463](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1439-L1463) |
| `neovide_cursor_vfx_particle_density` | `0.7` | 每移动 1 行生成粒子数 | [mod.rs#L102](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L102) | [L1455-L1466](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1455-L1466) |
| `neovide_cursor_vfx_particle_speed` | `10.0` | 粒子速度（像素/秒） | [mod.rs#L103](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L103) | [L1468-L1477](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1468-L1477) |
| `neovide_cursor_vfx_particle_phase` | `1.5` | 仅 railgun：粒子摆动的相位/质量感 | [mod.rs#L104](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L104) | [L1479-L1497](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1479-L1497) |
| `neovide_cursor_vfx_particle_curl` | `1.0` | 仅 railgun：粒子速度旋转速度 | [mod.rs#L105](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L105) | [L1499-L1515](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/website/docs/configuration.md#L1499-L1515) |

在当前 SHA 中，vfx 名称只有上述 6 个；`VfxMode::parse_from_value` 对未知名会记 error 并忽略（[cursor_vfx.rs#L65-L85](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/cursor_vfx.rs#L65-L85)）。未发现旧版博客常提的 `wormhole` / `vortex` / `explosion` 等名称存在于源码中。

### 2.7 帧驱动、时长、性能与焦点

#### 2.7.1 动画 tick 的来源

- `Application::animate`（[window/application/mod.rs#L445-L483](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/application/mod.rs#L445-L483)）从 `refresh_rate_for_window` 取当前窗口刷新率（[window/wrapper/mod.rs#L1118-L1122](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/wrapper/mod.rs#L1118-L1122)，内部走 vsync 的 `get_refresh_rate`），得到基准 `dt`；再把“应到时间 - 已模拟时间”的差值做追赶：差值 ≥ 一帧则一次补上，否则分 10 帧平滑。若 `delta > 1000ms` 视为长时间卡顿，重置计时并只模拟一帧（[#L456-L475](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/application/mod.rs#L456-L475)）。
- `handle_animation_steps` 把 `dt` 拆成若干不超过 `MAX_ANIMATION_DT = 1.0/120.0` 秒的子步（[#L124](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/application/mod.rs#L124)、[#L433-L441](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/application/mod.rs#L433-L441)）。这保证临界阻尼弹簧的解析解在低帧率/卡顿时仍按小步积分，不会因一个巨大 `dt` 产生剧烈跳变；任一子步返回“仍在动画”就置 `ShouldRender::Immediately`。
- 每帧顺序：窗口 `animate` → 光标目标更新 → 光标弹簧/VFX 更新（[renderer/mod.rs#L508-L541](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/mod.rs#L508-L541)）。VFX 的 `update` 返回“是否还有粒子/高亮未结束”，与光标弹簧的 `animating` 取或，决定是否需要继续出帧（[cursor_renderer/mod.rs#L547-L575](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L547-L575)）。

#### 2.7.2 空闲不重绘

`prepare_and_animate` 每轮先 `prepare_frame`（光标这里是闪烁状态）得到 `ShouldRender`，再判断是否 `animate`/`schedule_render`；当状态为 `Wait` 且应用 idle 时，不模拟也不重绘，并清理字体缓存（[window/application/mod.rs#L560-L624](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/application/mod.rs#L560-L624)）。`ShouldRender` 的合并规则保证 `Immediately` 优先、多个 `Deadline` 取最早（[#L77-L107](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/application/mod.rs#L77-L107)）。所以无动画时不会有空转的每秒 60/120 帧重绘。

#### 2.7.3 焦点与可见性

- 渲染器把 `WindowEvent::Focused` 转发给光标渲染器（[renderer/mod.rs#L276-L278](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/mod.rs#L276-L278)），后者记录 `window_has_focus`（[cursor_renderer/mod.rs#L293-L297](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L293-L297)）。
- 失焦且 shape 为 Block 时，不再画实心块，而用 `unfocused_outline_width` 画空心轮廓；beam/underline 保持原样（[#L416-L421](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L416-L421)，轮廓构造见 [#L600-L633](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L600-L633)）。
- 应用层另有 `FocusedState::{Focused, UnfocusedNotDrawn, Unfocused}`：失焦窗口先进入 `UnfocusedNotDrawn`，下一次绘制后转 `Unfocused`；`Unfocused` 使用 `refresh_rate_idle` 而不是正常 `refresh_rate`（[window/application/mod.rs#L70-L75](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/application/mod.rs#L70-L75)、[#L323-L336](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/application/mod.rs#L323-L336)、[#L486-L500](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/application/mod.rs#L486-L500)、焦点事件在 [#L689-L699](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/window/application/mod.rs#L689-L699)）。这样后台窗口不会以高刷新率做光标动画。
- Neovim `busy_start` 时 `cursor.enabled = false`，`animate` 直接返回 `false`（[cursor_renderer/mod.rs#L472-L474](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L472-L474)），`draw` 在 `cursor.enabled` 为假时提前返回（[#L405-L407](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L405-L407)）。

#### 2.7.4 首帧 / 启动的哨兵值

`Corner::new` 把 `previous_destination` 初始化为 `(-1000, -1000)`、`current_position` 为 `(0,0)`、`animation_length` 为 `0.0`（[cursor_renderer/mod.rs#L122-L134](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L122-L134)）。由于 `animation_length == 0` 时弹簧第一步就 `animation_length <= dt` → `reset()` 并吸附，`animate` 又在 `center_destination == PixelPos::ZERO` 时整段跳过（[#L511](https://github.com/neovide/neovide/blob/ee4fbb2cc5fe54b9c6eb2a0e0cb9d789fdfc72d0/src/renderer/cursor_renderer/mod.rs#L511)），首帧不会出现从哨兵坐标滑入的异常动画；只有收到首个真实目标、`jump()` 设置了非零时长后才进入正常补间。

## 3. 对 Natcatty 的可借鉴点（简要）

1. **用临界阻尼弹簧而不是 ease 曲线**：Neovide 的解析解只需 `(position, velocity, dt, animation_length)`，天然支持目标在动画中途再次改变（重设残差即可），不需要维护“进度百分比 + 起止点”，非常适合终端里连续敲键/滚动时不断打断的移动。可直接照搬 `CriticallyDampedSpringAnimation` 的公式与 `omega = 4/T` 的时长语义。
2. **`trail_size` 可作为“角速度差”而非粒子**：如果 Natcatty 只想要运动拉伸感，不必实现完整粒子系统，按运动方向给四个角不同动画时长即可，成本极低。
3. **长动画必须切子步**：Neovide 把每帧 `dt` 限制在 1/120s 再积分，并丢弃 >1s 的卡顿增量。Go 侧若用逐帧欧拉/解析弹簧，也应这样做，避免恢复窗口/断点调试后光标瞬移或爆炸。
4. **闪烁用 Deadline 调度**：把下一次状态切换时间交给事件循环，空闲时完全不重绘；比固定 16ms tick 省电，也比“每帧判断是否该闪”精确。
5. **块光标要重绘被覆盖字符**：不是画一个色块就完事；剪裁 + 用光标前景色重画该格字符，才能在反色/高亮下保持可读。宽字符要用“下一个单元格为空”判定并把 block 宽度翻倍。

## 4. 未能验证 / 需要注意

- 本报告只基于 `ee4fbb2c…` 这一天的 `main`。Neovide 迭代很快，行号/默认值可能随版本变化；引用时务必带上该 SHA。
- 官方文档 `website/docs/configuration.md` 与源码在 `vfx_particle_highlight_lifetime = 0` 的行为上不一致（见 2.4.2），以源码为准。
- VFX 的遮挡问题：源码明确是“光标 + VFX 画在文字之上”，没有图层下沉或遮挡剔除；如果希望粒子不压文字，需要自行设计渲染顺序，不能照搬现实现状。
- 未使用 `gerr`/网络抓取 `raw.githubusercontent.com` 之外的二手资料；所有 Neovide 代码均来自本地 shallow clone 的 HEAD `ee4fbb2c…`，Neovim 文档来自 tag `v0.11.4` 的 peeled commit `cec0ecab…`。
