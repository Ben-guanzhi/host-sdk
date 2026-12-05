# host-sdk

L2 平台服务层 —— 所有产品宿主（L3 绑定 + L4 产品）共用的、产品无关的能力 SDK。
模块路径 `github.com/Ben-guanzhi/host-sdk`，Go 1.26.0。

依赖方向严格遵守工作区架构宪法：**host-sdk 只依赖 L1 内核 `dbcore` 的公开包**
（`dbcore`、`dbcore/keyset`、`dbcore/sqltext` 等），不导入任何产品 `internal/` 路径，
也不引入任何 UI / 渲染栈依赖。

> **v1.0.0 API 稳定承诺**：自 `v1.0.0` 起，已导出的包名、类型名、函数签名、
> JSON 标签与错误语义按 Go module semver 承诺兼容；只有 major 版本才允许破坏。
> 新能力以 minor 版本追加。尚未迁移的能力仍返回 `ErrNotImplemented`，不会输出
> 半检查的 SQL 或伪造缓存结果；这是受支持行为，不是 API 变更。
> 迁移/替换实现时保持签名不变；确需破坏性调整先开 RFC，再发 major。

## go.mod 与本地开发

`go.mod` 只声明 `require github.com/Ben-guanzhi/dbcore v0.18.4`，**没有 `replace`**
（这是硬性架构规则：新克隆必须能 `go get` 构建）。本地编辑 dbcore 时，由父目录
`go.work`（`D:\tools\db\go.work`，不在本仓内、不要修改）提供本地覆盖；lead 负责
把本模块加入 workspace。单独构建本模块时用 `GOWORK=off`。

## 包地图

| 包 | 来源 | 状态 | 说明 |
|---|---|---|---|
| `session` | 新定义（对齐 `workspace-spec/proto/session.proto`） | SKELETON | 中立 `ConnectionSpec` / `Handle` / `Manager`，引擎仅暴露 `DatabaseKind` + 能力接口；连接池/事务实例仍归产品 |
| `gridmodel` | 新定义（对齐 `proto/grid.proto`） | SKELETON | 结果列、行、文本游标、请求/响应形状；`dbcore.Value` ↔ Go value 的适配 |
| `catalog` | TableProGo `internal/catalogmodel` | SKELETON | 表/列/索引/外键/触发器/约束/DDL 的中立形状；`FromKernel*` 适配器；读目录走 `dbcore.SQLDriver` |
| `paging` | TableProGo `internal/paging` | **已实现（薄适配）** | `Keys`/`Where`/`PageCursors`/`Order`/`SeekableKeyType` 全部委托 `dbcore/keyset`，SDK 只做 `catalog.ColumnInfo` → `dbcore.ColumnInfo` 映射 |
| `filters` | TableProGo `internal/filters` | **已实现（薄适配）** | `Where` 已提升：列匹配 + `dbcore/sqltext` 引号/字面量渲染 + 各方言 contains 转义；无引擎知识、无产品类型 |
| `changes` | TableProGo `internal/changes` | **已实现（薄适配）** | `Build`/`BuildPlan`/`BuildUpdates` 已提升：行位置上下文、乐观守卫、insert/update/delete 渲染，全部委托 `dbcore/sqltext`；无引擎知识 |
| `pool` | TableProGo `internal/pool` | **已实现** | LRU 缓存 + 全局准入闸门（`GlobalMaxPools`/`GlobalGateTimeout`）+ 全局拨号闸门 + 无 Sink 时的 fence/异步 drain；有 Sink 时由产品决定关闭时机 |
| `catalogsnap` | TableProGo `internal/catalogsnap` | **已实现** | `Rows`/`Walks`/`Invalidate`/`Snapshot`：generation/TTL 缓存、并发 join 单次 walk、PerDatabase/Total/Databases 上限；`Snapshot` 失败返回 `ErrUnusable` |

`internal/sdkerror` 提供全局 `ErrNotImplemented` 哨兵，可用 `errors.Is` 判断。

## 迁移顺序（来自 workspace-redesign 3.2）

`pool → paging → filters → changes → catalogsnap → catalogmodel`

理由（按被依赖关系排序）：

1. **pool** —— 最底层、被所有需要跨库会话的宿主共享，且不依赖其他待提升包；
2. **paging** —— 已经只依赖 `dbcore/keyset`，只需保留 `catalogmodel.ColumnInfo → dbcore.ColumnInfo` 的适配，可直接迁移；
3. **filters** —— 依赖 `catalogmodel` 与 `changes` 的精确数字字面量，必须在二者形状就位后迁移；
4. **changes** —— 依赖 `catalogmodel` 的列类型与 `dbcore/sqltext`，是写回链路的核心，单独成 PR 便于回滚；
5. **catalogsnap** —— 依赖 `catalogmodel` 的形状与产品侧 `Source`（驱动/连接池），最后提升；
6. **catalogmodel** —— 虽然被前面所有包引用，但它是纯数据结构、无逻辑，在 SDK 里以 `catalog` 包先行定义中立形状，最后让 TableProGo 切成本包类型别名（保持 JSON 标签不变）。

每个包一个 PR，独立可回滚。TableProGo 侧的改造模式统一为：
`require github.com/Ben-guanzhi/host-sdk vX.Y.Z` + 薄适配层（类型别名 / 函数转发），
**保持现有全部测试通过**；不得改动内核私有路径导入。

## 产品如何接入

```go
import (
    "github.com/Ben-guanzhi/host-sdk/paging"
    "github.com/Ben-guanzhi/host-sdk/catalog"
)

// 产品侧仍持有 catalog 数据；分页直接消费 SDK。
keys := paging.Keys("postgres", myCatalogColumns, nil)
where, args, err := paging.Where("postgres", keys, cursor, false)
```

步骤：

1. 产品 `go.mod` 增加 `require github.com/Ben-guanzhi/host-sdk vX.Y.Z`；
2. 原 `internal/paging` 等包改成 thin adapter：类型别名 + 转发到 SDK 同名函数；
   JSON 标签与客户端协议保持不变；
3.跑原产品的 `go test ./...`，全绿后再删除被替代的内部实现；
4. 遇到 `ErrNotImplemented`：继续使用产品原实现，或在产品薄适配里直接调用
   `dbcore/sqltext` 等公开包，等对应迁移 PR 落地后再删除该临时代码。

## NOT YET IMPLEMENTED 清单

- `session.Manager` 的具体实现（open/close、每库路由、事务注册）——产品侧仍持有；
- `gridmodel.Render`（渲染属于 L3 宿主绑定，不属于 SDK）；
- `catalog.ReadStructure`（目录 walk 需持有 `dbcore.SQLDriver` 会话）；
- `filters.Where` 的 SQL 字面量/方言渲染；
- `changes.Build` / `BuildPlan` / `BuildUpdates` 的语句生成；
- `pool` 的全局准入闸门与 eviction 后的异步 drain 关闭（`EvictNow` 返回哨兵）；
- `catalogsnap.Cache.Rows` / `Walks` / `Invalidate` 的生成计数与 TTL 缓存策略。

## 验证

```powershell
GOWORK=off go build ./...
GOWORK=off go test ./...
```

测试均为纯内存单测，不需要任何数据库。

## extension：可选件宿主运行时（ADR-001 / P2）

`extension` 包是可选件（extension / plugin / tool）的宿主运行时，只含机制、不含业务：

| 文件 | 内容 |
|---|---|
| `state.go` | 生命周期状态机 `absent → installed → enabled ⇄ disabled`，非法迁移一律拒绝且不改状态 |
| `permission.go` | 权限代理：默认拒绝，未声明即无；拒绝写审计（只含能力名） |
| `manager.go` | 注册表：安装 / 启用 / 禁用 / 卸载 / 回滚，软依赖解析，同一组件的迁移串行化 |
| `store.go` | 内存与文件两种持久化（原子写） |
| `points.go` | 12 个扩展点接口（10 组）及其注册表 |
| `version.go` | 宿主兼容窗口匹配（`>=3.2.0 <5.0.0`、`^`、`~`） |

约束与边界：

- **依赖方向（R8）**：host-sdk 的其它包不得 import 本包，`extension_claims_test.go`（模块根）守护；
  同一文件还检查 go.mod 无本地 replace、权限不越界、依赖图无环、未使用 `-buildmode=plugin`。
- **不做 WASM 插件宿主**：`runtime=wasm` 是保留值，`Install` 直接拒绝（`ErrUnsupportedRuntime`）。
- **卸载**：先停引用，再导出数据，最后清注册。导出失败时组件保留（已启用的会停在 `disabled`）。
  `requiresNoActiveConnection` 为真且有活动连接时，卸载在任何东西被拆掉之前就被拒绝。
  与路线图写的顺序（清注册在导出之前）不同：先清注册再导出，一旦导出失败用户数据就丢了，违反 R10。
- **manifest 加载器**：`extension.LoadManifest(data)` 用随 Go 绑定嵌入的
  `extension-manifest.schema.json`（workspace-spec ≥ v0.7.0）校验 manifest，再转换成生成的
  `spec.ExtensionManifest`。枚举字面量（`net:db`、`plugin/v2`）经绑定生成的映射表转换
  （workspace-spec ≥ v0.9.0），没有手写对照表；`runtime=wasm` 即使通过 schema 也被拒绝。
  宿主拿到结果后，用 `spec.Permission_wire_name` 还原权限字面量再调用 `Install`。
  契约新增枚举字段时 `TestLoadManifestKnowsEveryEnumOfTheContract` 会失败，提醒补转换。

验证：`GOWORK=off go test ./...`，`CGO_ENABLED=1 go test -race ./extension/ .`。
