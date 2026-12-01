# 客体插件化与 macOS 剥离方案

> 状态：待评审。本文描述从现有代码走到"与客体无关的主程序 + macOS 外部插件"的路径。[plugin-architecture.md](plugin-architecture.md) 记录的是插件系统当前的权威设计；本文的每一步合入时，同步修改该文对应章节（§3.2、§5.3、§5.4、§12 等），两份文档不得长期并存矛盾。

## 1. 目标与边界

- **终态**：主程序是与客体无关的本地虚拟机工作台。macOS 能力作为外部插件（独立仓库、独立发布）提供；主程序的源码、文档、语言词表、发布物与运行时流水线不含 macOS 专属内容。
- **过渡态**：macOS 先成为内置插件 `builtin.guest.macos`，仍随 `reims-go.exe` 编译。过渡期只保证两件事，以免外置时再做一次迁移：
  - **职责与数据按终态划分**：设置、参数账本、VM 归属、启动准备从一开始就归 macOS 插件与它的驱动所有。
  - **调用面按终态收敛**：macOS 代码只经驱动接口、Hook 与宿主服务使用宿主；它对宿主 Go 包的依赖逐步收敛到可公开的 `pkg/` 包（第 6 节的反向棘轮）。
  - 界面是唯一允许的例外：过渡期可挂载原生页面，步骤 5 替换。
- **特权按角色而不是按 ID 前缀**：宿主内置插件（留在主程序的部分）保留现有特权；拥有某台 VM 的驱动，对该 VM 的启动参数拥有完整控制（含 `-drive`、`-chardev`、`-qmp` 等），无论它是内置还是外部。外部驱动本身是 L3 原生程序，拥有完整账户权限，这不构成提权；第三方 Hook 仍受现有脱敏、超时与参数族限制。
- **Linux 驱动**用于验证接口通用性，按 plugin-architecture.md Phase 4 以独立仓库的 L3 插件实现。Android 只预留接口。
- **不在本方案内**：常驻后台服务、OCI 分发、运行态热迁移、整盘导出导入、稳定 VM ID（第 8 节）。
- 哪些内容构成法律风险、需剥离到什么程度，不由本文判断，见第 9 节。

## 2. 现状

macOS 代码已集中到 `internal/macos/`（`installer`、`opencore`、`installguide`、`reims`、`macosdriver`）与 `frontend/src/macos/`，宿主到 macOS 的 import 由两处棘轮测试守住（[architecture.md](architecture.md) §4.8）。仍需解决的问题：

### 2.1 身份与数据

| 问题 | 现状 |
| :--- | :--- |
| 驱动 ID 与旧插件 ID 混用 | `builtin.driver.reims-macos` 同时列在 `builtin.RetiredIDs` 中，不能直接拿来做新插件 ID |
| 设置迁移不原子 | `MigrateRetired` 先落盘删除旧记录，再单独落盘新设置；两次写盘之间退出会丢失用户关闭过的选项 |
| 安装引导独立成插件 | `builtin.install-guide` 是独立可选插件，内容是纯 macOS 的安装与恢复引导 |
| 使用中保护依赖静态声明 | 使用中检查经 `DeclaredDriverIDs` 读取清单的 `guestDrivers`；`builtin.core` 在激活时动态注册驱动，未静态声明。核心插件不可停用所以目前无害，macOS 插件可停用后会失效 |
| VM 以裸名称索引 | `PluginRecord.VMSettings` 以 VM 名为键；宿主内存态（`transitions`、`pendingChanges`、`rebootWatchers`、`diskPaths`、`procSamples`）、Guest Tools 注册表、缩略图与键入锁、日志来源同样以名称索引；界面进程交接参数 `--start-vm=` 不带驱动 |
| VM 目录只有一个根 | 路由与"驱动不可用"扫描只看 `<DataRoot>/data/reims-ctl/vms` |
| 运行时只能选一个 | `config.ActiveRuntime` 是单个字符串；非默认种类直接取已安装列表第一项；已装多个 reims-vgpu 运行时且未选定时，所有依赖运行时的功能失败 |

### 2.2 数据目录写入

GUI 启动、首次设置、`SetDataRoot`、CLI 各自打开数据目录；迁移失败时 GUI 只记日志、CLI 只打印警告；`SetDataRoot` 先保存配置再迁移；首次设置完成前，宿主已把默认建议目录当作数据目录读写；版本戳损坏时按 v0 重跑；没有跨进程写锁。

### 2.3 启动链路

| 问题 | 现状 |
| :--- | :--- |
| 启动入口 | GUI 的 `App.StartVM` 直接取 reims 客户端、自做 WHPX 检查，启动事件写死 macOS 驱动 ID 与能力；CLI 有直接启动（`startVM`）与交给界面进程（`startInWindow`）两条路径 |
| 启动准备放在公共 Hook | `builtin.core` 的 `vm.beforeStart` 依次执行离线辅助盘、恢复启动、引导语言、WHPX 兼容降级、Win10 冷重启五步；恢复与语言两步在回调里直接写恢复标记、改写 OpenCore 镜像，后续插件否决时磁盘已被改动 |
| 特权按前缀 | `BuiltinOnlyQEMUOptionFamilies`（`-drive`、`-chardev`、`-qmp`、`-fw_cfg`、`-global`、`-object`）、宿主环境变量白名单与 `PostStart` 动作都按 `builtin.` 前缀放行；外部插件的 `vm.beforeStart` 拿不到 `VMDir`、`ExtraArgs`、`InstallerPath`，单个回调限时 2 秒 |
| 驱动接口缺参数 | `Driver.Start` 只收 VM 名，不接收合并后的参数、环境变量与启动后动作；参数账本的合并结果在 `StartVM` 中经 `reims-ctl set --extra-args` 写入；`stripLegacyManagedExtraArgs` 在 `internal/app` 中直接调用 macOS 代码 |
| 调优不分驱动 | `host.EvaluateOptimizations` 一次算出绑核、irqchip、冷重启、独显与 CoW 建议 |

### 2.4 路由与界面

列表、详情、设置、停止、删除、日志等十余处直接调用 reims 客户端；`Router.ListAllVMs` 没有调用方且按名称去重；`Router.ResolveVM` 返回第一个同名结果；CLI 只有 `vm create --driver` 走驱动层；前端类型直接使用 `reims.VMDetail`，`CreateWizard`、`SettingsModal`、`lib/tasks.ts` 含 OpenCore、恢复、引导语言、无边框、安装包等字段与交互（不经 import，棘轮看不到）。

### 2.5 外置障碍

| 问题 | 现状 |
| :--- | :--- |
| Go 可见性 | `internal/macos/*` 导入宿主的 `internal/config`、`host`、`i18n`、`driver`、`plugin`、`runtime`、`vmstart`；外部仓库不能导入别的模块的 `internal/` 包 |
| SDK | `pkg/pluginsdk` 只有 JSON-RPC 骨架 |
| 反向宿主接口 | Sidecar 只能调用 `notify`、`audit`、`vm.spawn`、`vm.stop`、`vm.isRunning`；没有运行时查询、内存预检、绑核、日志与任务、进程退出、窗口信息等服务 |
| 外部界面 | 外部插件不能贡献整页界面；沙箱 iframe 没有文件选择、流式任务进度、弹窗与尺寸协调等桥接 |
| 非 import 耦合 | 全局脱敏器（`i18n.SetDetailRedactor`、插件管理器 `RedactFn`、排障包、界面错误上报）都直接用 `reims.RedactText`；`internal/runtime` 内置 `DefaultKind = "reims-vgpu"`、`reims-ctl` / `reims-util` 路径、reims 专用环境变量、按补丁推断能力与发布源；`locales/*/macos-glossary.json` 与 `internal/i18n/glossary.go`，以及 `vm`、`wizard`、`settings` 等词表中的 macOS 文案；`internal/app/macos_release.go`（`.reims-go-macos`）；数据目录禁止逗号源于 `reims-util`；`internal/host` 中面向 reims-vgpu / metal2vulkan 的显卡兼容判断；CLI 顶层 `installer` 子命令 |
| 外围文件 | `patches/`、`.github/workflows/build-runtime.yml`、`scripts/` 中的运行时打包与补丁脚本、`docs/portable-runtime-spec.md` |

## 3. 身份模型

| 身份 | 作用 | 规则 |
| :--- | :--- | :--- |
| 插件 ID | 启停、设置、贡献、参数账本归属 | 过渡期 `builtin.guest.macos`；外部插件不可使用 `builtin.` 前缀，换新 ID，经声明式承接接收旧 ID 的数据（见下） |
| 驱动 ID | 一台 VM 由谁管理，写在 VM 目录的 `.reims-go-driver` | 过渡期保留 `builtin.driver.reims-macos`；外部驱动换新 ID，并把旧 ID 声明为别名，已有标记不改写 |
| 运行时种类 | 安装哪套可执行程序、驱动要求的接口版本 | 每种类单独选定活跃运行时（步骤 3.5） |
| VM 引用 `VMRef` | 一次操作、一份设置或一项内存状态针对哪台 VM | `{驱动 ID, 驱动内名称}`，自步骤 2 起贯穿宿主；稳定 VM ID 见第 8 节 |
| VM 目录根 | 驱动的 VM 放在哪里 | 驱动在清单中静态声明自己的 VM 根目录（相对 DataRoot）；macOS 驱动声明现有的 `data/reims-ctl/vms`。停用的驱动清单仍可读，宿主据此扫描"驱动不可用"的 VM，两个驱动的同名 VM 不会在磁盘上冲突 |

**声明式承接**：外部插件在清单中声明 `replaces`（它承接的旧插件 ID）与驱动 `aliases`（它承接的旧驱动 ID）。宿主在**安装或首次激活该插件时**把旧 ID 名下的设置、参数账本条目与按 VM 设置转给它，并让带旧驱动 ID 标记的 VM 归它管理。约束：

- 宿主在旧插件消失后保留其 `state.json` 记录与账本条目，直到有插件承接，期间这些 VM 显示"驱动不可用"。
- 承接 `builtin.*` ID 只允许信任等级为 `official` 的包，或经用户逐项确认，防止任意插件接管已有 VM。
- 主程序不硬编码任何 macOS 新旧 ID 映射。数据迁移带入的 `driver.RenamedDriverIDs` 只用于主程序内部的内置驱动改名，外部插件改名一律走 `aliases`。

驱动 ID 从此与插件 ID 分开：步骤 1 将 `builtin.driver.reims-macos` 移出 `RetiredIDs`，只有正式发布过的旧记录进入迁移清单：`builtin.core` 的设置与账本，以及 `builtin.install-guide` 的启停。未公开发布过的独立 theme/driver、compat/prep 插件记录不迁移、不删除。

## 4. 分步方案

每一步单独合入、单独发布，完成后对应的棘轮例外缩短（第 6 节）。

### 步骤 0：数据目录写入保护

后续每一步的数据迁移都依赖它；不依赖第 3 节的任何决定，可以立即开始。

- **统一打开入口**：新增宿主包（暂名 `internal/dataroot`），GUI 启动（`config.Resolve`）、首次设置（`CompleteSetup`）、切换目录（`SetDataRoot`）与 CLI 都经它进入。顺序为：
  1. 不加锁读取版本戳。版本高于本程序、或版本戳无法解析时，以只读模式返回，**不创建锁文件、不写任何文件**。
  2. 需要迁移或即将写入时，才创建并获取写锁，**拿锁后重新读取版本戳**，再决定是否迁移。另一个进程已完成迁移时直接返回。
  3. 迁移完成、版本戳写入后释放写锁。
- **写锁**：把 `internal/macos/installer` 中基于 `LockFileEx` 的文件锁上提为宿主公共实现（`internal/filelock`），锁文件放在数据目录内，只在迁移时持有。配置与 `state.json` 都以临时文件加改名的方式原子写入，单次写入不会留下残缺文件，因此不为单次写入加锁；GUI 与 CLI 同时修改同一份配置时的相互覆盖不在本步解决。
- **只读诊断模式**：GUI 不启动插件、不轮询虚拟机，以只读界面代替工作台，说明原因与详细信息，可选择其他目录；版本记录损坏时提供显式"修复（从 v0 重新迁移）"，另一进程升级中或升级失败时提供"重试"。CLI 只放行 `version`、`help` 与 `doctor`，其他命令以非零退出码拒绝。
- **写入点清单**（只读模式与首次设置前全部拦截）：`reims-go.json`、`plugins/state.json` 与其备份、市场索引缓存、版本戳、启动哨兵 `.startup-sentinel`、`cli-start-*.json`、界面健康日志 `logs/ui-health.log`、应用更新后对更新下载目录的清理、VM 目录内的参数账本与归属标记。`CompleteSetup` 对候选目录的可写性探测（`.write-test-*`）只针对用户已选定的目录，保留。
- **首次设置前零写入**：`needsSetup` 期间不把默认建议目录当作数据目录，数据迁移、插件状态与配置保存都要等目录选定。`REIMS_GO_FIRST_RUN` 测试模式必须同时指定隔离的数据目录，否则拒绝启动。
- **CLI 交给界面进程**：`location.json` 位于数据目录之外。CLI 未指定数据目录、经单实例交给界面进程时，以界面进程当前打开的目录为准；该目录处于只读模式时，写命令被拒绝并说明原因。
- **`MigrateRetired` 一次落盘**：删除旧记录与写入新设置合并为一次 `state.json` 原子替换。

**验收**
- 高版本或版本戳损坏的数据目录：GUI 进入只读模式、CLI 写命令被拒，目录内无任何文件（含锁文件）被创建或修改。
- 首次设置测试模式与设置完成前，默认建议目录内无任何文件被创建或修改。
- 在 `MigrateRetired` 两步之间模拟退出，重启后用户关闭的选项仍为关闭。
- GUI 与 CLI 同时启动并触发迁移，迁移只执行一次，结果一致。

### 步骤 1：macOS 插件身份与元数据迁移（已落地，合并至 v3）

- 新增内置插件 `builtin.guest.macos`，注册代码放在 `internal/macos/guest` 内，由 GUI 与 CLI 组装入口注册。`builtin.core` 只保留客体无关的默认主题。过渡期 macOS 插件默认启用，以保留存量 VM 的升级行为。
- **安装引导并入**：`builtin.install-guide` 并入 `builtin.guest.macos`，成为它的一个可开关功能；旧 ID 退役，用户原来的启用状态转为新插件的对应设置。外部 macOS 插件因此只是一个包。
- **静态声明驱动**：新插件在清单 `guestDrivers` 中静态声明 `builtin.driver.reims-macos`，运行中检查才能阻止在 macOS VM 运行时停用它，使用中检查才能阻止在仍有 macOS VM 时卸载它。
- **设置迁移**：`whpx_fallback`、`win10_cold_reboot` 从 `builtin.core` 转给新插件，合并顺序为"新插件显式值 → 旧插件显式值 → 默认值"。
- **参数账本迁移**：每台 VM 的账本中，只把已知由 macOS 启动步骤写入的条目转给新插件；用户手动参数与其他插件的条目保持原所有者。无账本的旧 VM（老版本或 CLI 直接启动过）由 `stripLegacyManagedExtraArgs` 兜底，该函数随之迁入 macOS 代码。
- **迁移方式**：在写锁下先备份受影响的小文件，一次替换 `state.json`，各步可重复执行，全部校验通过后才写版本戳 v3；与步骤 2a 的 VMRef 设置键转换共用一次 `state.json` 读取和写入，保留升级前原始备份。VM 目录、磁盘、快照、CoW 父盘与 `vm.toml` 不移动。
- **反向棘轮**：新增"`internal/macos/` 只能导入列入清单的宿主包"的测试，清单从现状开始，只减不增。

**验收**
- 从 v0.2.x 直升：用户关闭过的兼容选项与安装引导开关保持原值，手动设置的 `kernel-irqchip` 仍优先。
- 迁移中途退出后重启，迁移可继续，结果与一次完成相同。
- 同一台 VM 连续启动两次，参数不重复追加，辅助盘不重复挂载。

### 步骤 2：VM 引用与启动链路

**2a. `VMRef` 身份、内部索引与 list/start/stop 用户入口已落地**（原计划在步骤 3，提前是因为统一启动入口就要按归属解析 VM）

- 引入 `VMRef{DriverID, Name}`；`Router.ResolveVM` 遇到多个同名结果时返回歧义错误；`ListAllVMs` 不再按名称去重。
- 驱动在清单中声明 VM 根目录（第 3 节），路由与"驱动不可用"扫描遍历所有已声明的根。
- 宿主内存态、Guest Tools 注册表、缩略图与键入锁、日志来源改为按 `VMRef` 索引；对客体已经暴露的访问路径保留兼容。
- `PluginRecord.VMSettings` 的键改为 `VMRef` 的规范字符串，与步骤 1 共用版本 v3 的一次写入：已有键全部归属 `builtin.driver.reims-macos`。
- 界面进程交接参数增加驱动；只给名称且不重名时仍可用。

**2b. 驱动自有准备与第三方意图分开（已落地）**

- `Driver.Start` 改为接收启动请求：`VMRef`、第三方插件经 `vm.beforeStart` 给出的意图（参数片段、环境变量、启动后动作），以及日志输出。
- 启动前检查（WHPX、运行时兼容）与启动准备由驱动自己完成。macOS 的离线辅助盘、恢复启动、引导语言、WHPX 兼容降级、Win10 冷重启、Guest Tools 辅助盘从 `vm.beforeStart` 移入 macOS 驱动的 `Start`，"先准备恢复环境，再写引导语言"的顺序由驱动保证。
- 参数账本的合并与写入（对 reims 即 `reims-ctl set --extra-args`）由驱动执行，宿主以公共函数提供账本合并逻辑。
- `vm.beforeStart` 只留给第三方插件，继续脱敏、限时、限参数族。驱动在完成全部第三方 Hook、无人否决之后才改动磁盘，因此不需要通用回滚：准备步骤保持可重复执行，任一步失败即中止启动并明确报错；用户选择恢复启动而准备失败时，不悄悄转为普通启动。
- 特权按第 1 节的角色规则判定：驱动对自己的 VM 拥有完整参数控制；宿主内置插件保留现有白名单；其他插件按现有限制。

**2c. 统一入口与职责拆分（已落地）**

- 新增生命周期模块（暂名 `internal/lifecycle`），GUI 的 `StartVM` 与 CLI 的 `startVM` 都调用它，`startInWindow` 交给界面进程后同样进入它。宿主负责按 `VMRef` 解析驱动、串行化同一台 VM 的操作、派发事件（驱动 ID、运行时与能力取自该 VM）、任务与日志、进程退出监视。
- **拆分 `vmstart`**：提交内存检查、P 核绑核、亲和性配置留在宿主；离线辅助盘、恢复标记与 OpenCore 相关步骤迁入 `internal/macos/`。
- **拆分 Guest Tools**：传输、剪贴板与共享目录留在宿主（`guest-tools.transport` 服务），macOS 客体代理与辅助盘镜像（`BuildToolsDiskImage` 等）迁入 `internal/macos/`；镜像构建由 macOS 驱动在全部启动 Hook 通过后执行。
- **拆分调优判定**：宿主只报告探测事实；驱动针对选中的 VM 结合运行时能力给出建议，设置页与实际启动共用同一份判定。`kernel-irqchip`、WHPX 兼容降级与冷重启补偿的策略归 macOS 驱动。

**验收**
- 升级后用原有 macOS VM 验证：恢复引导、离线辅助盘、引导语言、冷重启监视、Guest Tools 与升级前行为一致；按 VM 的插件设置不丢失。
- 第三方插件否决启动时，VM 目录与 OpenCore 镜像未被修改。
- 测试驱动在相同宿主探测结果下，不会收到 OpenCore、辅助盘或冷重启参数。

### 步骤 3：其余入口统一路由（通用 App/CLI 已去 reims 直调，原生 macOS 流程按文件例外隔离）

- **后端**：VM 列表与轮询、详情、创建、设置、停止、重启、删除、日志、弹出安装介质，以及快照、克隆、磁盘、缩略图、统计、排障采集、亲和性等流程，全部经生命周期模块按 `VMRef` 路由。
- **CLI**：`vm` 子命令全部走驱动层，重名时要求 `--driver`。顶层 `installer` 子命令改由 macOS 插件经 `commands` 扩展点贡献，宿主 CLI 提供插件命令转发。
- **前端**：改用通用 VM 模型（名称、驱动、状态、CPU、内存、磁盘摘要、可用操作），按驱动能力位显示入口，后端执行时同样校验能力。`CreateWizard`、`SettingsModal` 中的 macOS 字段改为驱动的 `CreateSchema` / `SettingsSchema` 或插件页面。
- **macOS 界面**：安装包页、在线恢复、版本图、OpenCore 设置由 macOS 插件贡献；过渡期经同一处注册表挂载 `frontend/src/macos/` 内的原生页面。

**验收**
- 在测试装配中不注册 macOS 插件：工作台仍可用测试驱动完成"创建 → 启动 → 停止 → 删除"。
- 两个驱动各有一台名为 `dev` 的 VM：两台都出现在列表、各自的按 VM 设置互不覆盖；停止其中一台只调用其所属驱动。
- 恢复 macOS 插件后，原有 macOS VM 沿原路径启动，无需转换磁盘或重建配置。

### 步骤 3.5：宿主服务与按种类的运行时

Linux 驱动（步骤 4）与 macOS 外置（步骤 5）共同的前置条件，可在步骤 2 之后与步骤 3 并行开发。

- **按种类选定运行时**：配置改为每个运行时种类各记一个活跃运行时，随数据版本迁移现有的单值；只读操作在未选定时临时使用该种类最新安装的运行时、不写回配置，启动与创建前要求选定（待决，见第 9 节）。
- **运行时与 reims 解耦**：`internal/runtime` 只保留按种类的通用安装、校验、切换与环境构造；reims-vgpu 的默认种类、`reims-ctl` / `reims-util` 路径、专用环境变量、按补丁推断能力与发布源，改由运行时种类声明提供（过渡期由 macOS 插件声明）。
- **反向宿主接口扩充**（同时进入 `pkg/pluginsdk` 的公开类型）：运行时查询（按种类返回路径与能力）、提交内存预检、绑核、日志与任务进度、进程退出通知、QMP 访问、VM 窗口信息与宿主明暗主题事件（安装引导浮层需要）。每项按权限校验。
- **脱敏注册**：宿主提供通用脱敏层，插件可注册自己的脱敏规则；全局脱敏器、插件管理器、排障包与界面错误上报改用它。macOS 的规则由 macOS 插件注册。

### 步骤 4：Linux 最小驱动与驱动契约测试

- 新增与具体驱动无关的契约测试集（暂名 `internal/driver/drivertest`），对每个驱动运行同一组用例：生命周期调用的幂等与可重试边界、错误分类，以及"进程已启动 / 控制通道可用 / 客体已就绪"三种状态的区分。
- Linux 驱动以独立仓库的 L3 插件实现，只依赖 `pkg/pluginsdk` 与反向宿主接口；先跑通一种镜像的创建、启动、停止与删除，再按 plugin-architecture.md Phase 4 的验收标准补齐。
- 只有出现两份以上重复实现时，才从中提取磁盘或 QEMU 公共模块。

**验收**：契约测试同时覆盖 macOS 内置驱动与 Linux 驱动；Linux 驱动不修改主程序源码即可接入。

### 步骤 5：macOS 外置

前置条件：

- **外部插件页面**：整页插件页面（iframe，插件自带前端包，宿主提供主题令牌与到插件自身 Sidecar 的桥接）、创建向导步骤槽位、VM 详情分区槽位。桥接至少提供：宿主文件与目录选择（返回宿主路径交给插件 Sidecar，iframe 内不可见）、长任务的注册与流式进度（下载、取消、退出前拦截活跃任务）、由宿主绘制的对话框、iframe 高度自适应与焦点和快捷键传递。
- **运行时需求声明**：插件在清单中声明需要的运行时种类与版本范围；缺少时宿主引导用户安装。运行时包不随插件安装事务自动拉取，插件之间的安装期依赖等出现真实用例再设计。
- **语言与文案**：`macos-glossary.json`、`internal/i18n/glossary.go` 与各词表中的 macOS 文案迁入 macOS 插件的 `l10n`；第三方语言包对 macOS 文案的翻译改为针对该插件的 `pluginOverrides`。
- **反向棘轮清零**：`internal/macos/` 不再导入任何宿主 `internal/` 包，只依赖 `pkg/`。
- **声明式承接可用**：`replaces` 与 `aliases`（第 3 节）已实现并有测试。

外置本身：

- 迁出清单：`internal/macos/`、`frontend/src/macos/`、macOS 词表、`patches/`、`.github/workflows/build-runtime.yml`、`scripts/` 中的运行时打包与补丁脚本、`docs/portable-runtime-spec.md` 中 reims-vgpu 专属部分。用 `git filter-repo` 按清单生成 macOS 插件仓库，保留这部分历史；主仓库一次提交删除，并改写 README 与 AGENTS 中的产品定位。若历史本身也需剥离，改为反向拆分（第 9 节）。
- 发布不含 macOS 的主程序：已有 macOS VM 因归属标记与 macOS 驱动声明的 VM 根仍在列表中，显示"需要安装对应驱动插件"，由用户自行安装；主程序不自动安装、不默认推荐。用户安装外部 macOS 插件后，经声明式承接取回设置、账本与 VM 归属。

**验收**
- 主仓库删除迁出清单后，构建、测试与两处棘轮全部通过；对 `macOS`、`OpenCore`、`reims`、`Apple` 等词的全仓检索只剩明确列出的例外（如"驱动不可用"提示中的通用说法）。
- 安装外部 macOS 插件后，原有 macOS VM 无需转换即可启动，用户关闭过的选项保持关闭。

## 5. 顺序与并行

```mermaid
flowchart LR
    S0["步骤 0\n数据目录写入保护"] --> S1["步骤 1\nmacOS 插件身份\n与 v3 迁移"]
    S1 --> S2["步骤 2\nVMRef 与启动链路"]
    S2 --> S3["步骤 3\n其余入口统一路由"]
    S2 --> S35["步骤 3.5\n宿主服务与\n按种类的运行时"]
    S3 --> S4["步骤 4\nLinux 最小驱动"]
    S35 --> S4
    S3 --> S5["步骤 5\nmacOS 外置"]
    S35 --> S5
    P5["外部插件页面 · 承接机制\n语言迁出 · 反向棘轮清零"] --> S5
```

- 步骤 0 不依赖其他决定，可以立即开始；步骤 1、2 开始前需定下第 3 节的身份模型与第 1 节的特权规则。
- 步骤 3 与 3.5 可并行；外部插件页面、承接机制与语言迁出可在步骤 2 之后并行开发。
- 以法律目标为准时，最快路径仍要经过步骤 1–3.5；跳过它们会让外置时再做一次数据与职责迁移。

## 6. 棘轮与检查

**宿主 → macOS**（现有，`internal/archtest` 与 `frontend/scripts/test-macos-boundary.mjs`）：

| 例外 | 移除时机 |
| :--- | :--- |
| `internal/plugin/builtin`（仅源码的 Guest Tools 参数辅助） | 步骤 2：客体代理与辅助盘镜像迁出后移除；注册与测试例外已在步骤 1 移除 |
| `internal/datamigrate` | 步骤 5：历史 v3 迁移改为不依赖 macOS 实现的通用数据迁移后移除 |
| `internal/guesttools`（源码与测试） | 步骤 2：客体代理与辅助盘镜像迁出 |
| `internal/plugin`（仅测试） | 步骤 3：Sidecar 测试改用通用测试替身 |
| `internal/app`、`internal/cli` | 步骤 3：只剩一个组装文件注册 macOS 插件，例外细化到该文件 |
| 前端 `App.tsx`、`Sidebar.tsx`、`VMPage.tsx` | 步骤 3：改为插件贡献 |
| 组装文件 | 步骤 5：macOS 外置后删除 |

**macOS → 宿主 `internal/`**（步骤 1 新增）：清单从现状开始，随步骤 2 与 3.5 把依赖改到 `pkg/`，步骤 5 前清零。

**非 import 耦合**：import 棘轮看不到第 2.5 节所列的词表、脱敏、运行时、前端字段等耦合。不为它们另建常驻检查；各自在所属步骤内迁移，步骤 5 以一次全仓检索作为验收。

## 7. 风险

| 风险 | 应对 |
| :--- | :--- |
| 迁移改坏用户数据 | 步骤 0 的写锁、只读模式与一次落盘；迁移前备份小文件；只动元数据，不动磁盘 |
| 升级后 macOS VM 行为变化 | 每步以原有 macOS VM 做回归：恢复引导、辅助盘、引导语言、冷重启监视、Guest Tools、绑核 |
| 特权模型改变引入越权 | "驱动对自己的 VM 拥有完整参数控制"只授予 VM 的所属驱动；`builtin.*` 的承接只允许 `official` 包或用户逐项确认；改动单独评审 |
| `VMRef` 迁移遗漏某处按名索引的状态 | 步骤 2a 以"两台同名 VM"作为贯穿测试用例，覆盖设置、内存态、Guest Tools 与交接参数 |
| 新旧版本混用 | 只读模式只保护新版本；降级支持的最低版本需明确公布（第 9 节） |
| 步骤之间长期停留在半迁移状态 | 每步自成闭环、可单独发布；棘轮清单只减不增 |
| 外部插件界面体验不及原生 | 过渡期保留原生页面；外置前以安装包页与恢复向导做可用性验收 |

## 8. 后续（不在本方案内）

触发条件出现时再立项：

- **稳定 VM ID**：VM 改名需要保持设置与历史、PID 复用或 CLI 超时重试出现实际问题时，引入 VM ID、一次开机的运行 ID 与一次长操作的操作 ID（参考 libvirt 的 UUID 与 containerd 将对象与运行分离的做法）。`VMRef` 届时作为人读入口保留。
- **重新接管**：管理进程重启后重新连接正在运行的 VM，GUI 退出后 CLI 能找回同一次运行。
- **常驻服务**：需要"GUI 退出后任务继续""多客户端订阅同一状态"或第三方程序调用时，再把生命周期模块放到用户级后台进程后，经 Windows 命名管道提供带版本的接口。
- **整盘迁移**：换盘、换电脑做成停机导出与导入；验收为原数据目录完全不可访问时，目标机仍能从带 CoW 子盘的副本启动。
- **升级交接**：进行中的创建、克隆、快照绑定发起时的驱动版本，运行中 VM 的控制权在重连验证后移交（参考 Magpie 插件宿主升级时的处理）。
- **插件间安装期依赖**：出现"插件 A 必须与插件 B 一起安装"的真实用例后再设计，届时优先考虑只提示、不自动求解。

## 9. 待决事项

步骤 1 开始前需要定下：

1. **特权规则**：是否接受第 1 节"按角色授予特权"的规则，替代现有按 `builtin.` 前缀放行。
2. **承接的信任要求**：承接 `builtin.*` ID 是只允许 `official` 包，还是也允许用户逐项确认。
3. **过渡期 macOS 插件是否默认启用**：步骤 1 暂取默认启用，保证升级无感；默认关闭更贴近剥离方向，但存量用户升级后会看到"驱动不可用"。最终实现仍待评审。

可在后续步骤前决定：

4. **多运行时未选定时的行为**（步骤 3.5）：建议只读操作临时使用最新安装的运行时、不写回配置，启动与创建前要求选定。
5. **降级支持**（步骤 0 发布前）：可安全退回的最低版本，以及只读模式的提示文案。
6. **剥离范围**（步骤 5）：法律风险具体涉及哪些内容（OpenCore 与 SMBIOS 处理、Apple 安装包下载、产品定位中的 macOS 字样、reims-vgpu 运行时），决定迁出清单的范围。
7. **官方市场是否上架 macOS 插件**（步骤 5）：上架方便用户，但官方索引仍与 macOS 产生关联。
8. **代码历史**（步骤 5）：只删除当前代码，还是让主程序以新仓库重新开始历史、本仓库保留为 macOS 插件仓库。
