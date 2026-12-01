# 同一服务器的多监听实例

启用实例模式后，PPanel 为该服务器的每条入站配置分配不可变的 `listener_id`。节点绑定、协议运行时、计费倍率和证书指纹都可以通过 `(server_id, listener_id)` 定位。协议类型继续表示 VLESS、VMess 等协议以及对应配置的解析方式。

## 一个实际配置

服务器 7 的两个入站均使用普通 TLS、SNI `node.example` 和 TCP 443。管理端收到的配置节选如下，ID 为示例值。

```json
{
  "protocols": [
    {
      "listener_id": "6681a48f-6d42-4b71-93bf-1d2637db9874",
      "type": "vless", "enable": true, "port": 443,
      "security": "tls", "sni": "node.example", "cert_mode": "self",
      "transport": "tcp", "ratio": 1
    },
    {
      "listener_id": "d6c98765-a28b-4708-8d40-d86a1c40d916",
      "type": "vless", "enable": true, "port": 443,
      "security": "tls", "sni": "node.example", "cert_mode": "self",
      "transport": "xhttp", "path": "/x", "ratio": 2
    }
  ]
}
```

在管理端建两个订阅节点，分别绑定第一和第二个 ID。只分配第一个节点的套餐只下发 TCP，并且只有第一个入站能拉到这份订阅的用户。两个节点都分配给套餐时，同一条订阅链接渲染两个条目。两个入站共用证书，Polaris 对每条连接只终止一次 TLS，再按解密后的流量选择入站。两路上报原始收发字节，面板按对应倍率计费，合计归入服务器 7。客户端沿用现有协议格式。

## 身份和存储

| 对象 | 契约 |
|---|---|
| 服务器 | `servers.id` 标识节点服务器，流量报表和排行按它汇总，CPU、内存、磁盘和最后心跳也按它记录。 |
| 监听实例 | 保留 `servers.protocols` JSON，每项增加后端生成的小写 UUIDv4 字符串 `listener_id`。服务器内包括禁用项在内必须唯一。新增、复制分配新 ID，编辑、重排、禁启、改端口或路径保留 ID。协议类型变更须新建实例并显式迁移引用。 |
| 订阅节点 | `nodes` 增加 `listener_id` 和索引 `(server_id, listener_id)`。一个节点绑定一个实例，多个节点可以指向同一实例，以支持不同外显域名、端口、标签或中转。保留 `nodes.id`、名称和对外地址端口，`nodes.protocol` 由绑定的实例填充，兼容现有查询。 |
| 端口与分流 | Polaris 继续按监听地址、网络、端口及已有的 `ingress_group` 建组，按实际 SNI、ALPN、Host、路径、升级握手等规则分流。ID 标识分流目标。若外层 SNI/ALPN 及内层 Host、路径和握手条件全部重叠，候选配置须报冲突，并显示双方 ID。 |

保留 JSON 可沿用既有的整台服务器读写及配置下发。后端在同一事务中锁住服务器记录，校验 ID 唯一性、节点引用和配置版本，再保存。新增节点、重绑、移除实例走同一把服务器锁；跨服务器重绑按服务器 ID 顺序加锁。删除正在被节点引用的监听返回冲突并给出引用它的节点 ID，管理端可先重绑。导入、复制服务器、V2Board 迁移也使用同一套绑定规则，如执行整套服务器与节点导入，需要同时重映射节点引用。管理端的“复制服务器”只复制配置，原订阅节点继续绑定原服务器。

管理端通过服务器列表中的 `listener_id_supported` 确认后端能力，空列表也支持协商。管理端按协议类型添加配置行，同一类型可有多行。新建行用临时 UI key，保存时省略 ID；已有行必须提交原 ID。保存成功后，管理端重新拉取完整列表和新修订号。未知 ID、重复 ID、跨服务器引用、类型不符均拒绝。基于旧版本编辑整表返回 409；密钥、未提交的扩展字段、服务端维护的 pin 依 ID 合并。复制配置默认重新生成实例专属密钥，绝不继承上报的 pin。节点选择器显示诸如 `VLESS · TCP · :443` 和 `VLESS · XHTTP · :443/x`，提交对应 ID。

## 节点 API 与兼容

保留整机配置入口 `GET /v2/server/{server_id}` 和旧 agent 使用的 `/v1/server/*`。新实例操作使用显式的 v2 路径。这样即使负载均衡误把实例流量上报发到旧后端，也会得到未命中路由的错误。若只给旧 URL 增加查询参数，旧后端可能忽略参数，按类型入账并返回成功。能力名为 `listener-id-v1`。新 agent 在拉配置时发送 `X-PPanel-Capabilities: listener-id-v1`，新面板在支持该契约的响应中确认，包括 304；实例模式的完整配置返回正数 `listener_revision`，兼容模式下对应值为零。管理端配置编辑推进该修订号，心跳和 pin 刷新单独作条件更新。响应的 `Vary` 包含 `Accept` 与能力头，ETag 区分表示形式和契约版本。新 agent 只有在面板确认能力后才使用实例契约。协商转换时重新取完整配置，不能把旧格式缓存当成带 ID 的配置。JSON 和 Protobuf 同步增加字段，仅分配空闲的 protobuf 字段号。

| 调用 | 实例契约 |
|---|---|
| 整机配置 | 启用的每个实例各返回一项。`protocols=vless` 返回所有匹配类型的启用实例。 |
| 单实例操作 | 统一前缀 `/v2/server/{server_id}/listeners/{listener_id}`，下挂 `GET /config`、`GET /users`、`POST /online`、`POST /traffic`、`GET /alivelist`、`POST /device`。请求头 `X-PPanel-Listener-Revision` 携带生成该请求或流量批次时使用的修订号。两级 ID 以路径为准，类型从配置取得；调用方如附带 `protocol` 则必须与规范化类型一致。复用既有鉴权、业务服务及 JSON/Protobuf 载荷。先认证和解析实例，再读缓存、授权或记账。 |
| 机器状态和证书 | 每台机器每个心跳周期向 `POST /v2/server/{server_id}/status` 发一次状态。在原有 CPU、内存、磁盘字段外增加已应用配置修订号 `listener_revision` 及 `listener_certificates` 对象，以监听 ID 为键、叶证书 SHA-256 为值。只对当前自签监听更新，用版本校验防止旧配置的迟到心跳覆盖新 pin。漏报某项表示没有更新。兼容模式下的 v1 status 仍接受旧单协议证书头。 |

兼容策略按服务器持久化。**兼容模式**维持每种规范化协议最多一项，节点继续按类型操作。管理端可在这种模式下升级节点软件，再切换该服务器。**实例模式**允许重复协议，只接受显式身份的实例请求。管理端在节点升级后逐台切换。即使后来只剩一个 VLESS，也不自动退回兼容模式，以免迟到的旧请求落到不同实例。

- 新面板 + 老 agent 在兼容模式沿用原响应。在实例模式，旧整机配置请求返回明确的 409 升级提示，旧的实例读写、流量上报也在产生副作用前拒绝。老管理端的整表回写同样受服务端保护。能力声明只用于协商，节点密钥仍负责认证。
- 新 Polaris + 老面板维持原类型身份。已绑定实例模式的部署若面板回退或配置突然缺 ID，应保留现行代次并报告错误。实例请求超时或返回 404/409 时保留未确认批次，禁止自动改走 v1。切换前须确认这个 ServerID 下实际运行的全部 agent 已升级，一次成功协商只能证明发请求的那个 agent 支持。
- 显式传了 ID 就按 ID 查。格式错误或类型不符返回 400，服务器内找不到该 ID 返回 404，缺少必需 ID、配置过期或绑定有歧义返回 409。用户拉取和新设备准入只接受启用实例。排空中的旧代次可沿原 ID 提交尾账，接收端使用退役时保留的授权和费率上下文；已入账批次优先按收据确认。新版 ppanel-node 的节点客户端及独立 Protobuf 定义支持实例模式，旧版本继续使用兼容模式。第三方面板适配器沿用原契约。

## 授权、计费和订阅

**服务器流量按 `server_id` 汇总，套餐用量按 `subscribe_id` 累加。** 现有后端先按协议倍率和生效的时段倍率换算上传、下载字节，再写入带服务器和订阅 ID 的流量日志。实例方案沿用这一报表口径。`listener_id` 用于识别上报来源、校验订阅范围、选取倍率和确认重试批次。服务器历史报表直接从流量日志汇总，无须关联当前的监听配置。[倍率换算](../../internal/module/network/internal/trafficagg/aggregator.go) · [服务器流量统计](../../internal/module/network/internal/repo/traffic.go)

例如服务器 7 上，同一订阅通过 A（1 倍）和 B（2 倍）各传输 1 GiB，时段倍率为 1。节点上报的原始流量合计 2 GiB，服务器 7 的报表和该订阅的用量各增加 3 GiB。之后把 A 删除并新增 C，A 已入账的流量仍归服务器 7；A 尚未确认的尾账沿原 ID 去重、计费，也只计入这台服务器一次。

- **用户范围**按绑定到该实例的节点 ID 和标签计算，复用现有套餐授权逻辑。用户列表、ETag、单次加载合并、准入索引和每入口在线快照使用实例作用域；服务器级缓存 generation 继续统一失效。迁移时隔离或作废旧类型缓存，在 Redis/Dragonfly 上复用已有 key 前缀及 hash tag 约定。
- **设备数**在申请租约前按实例校验 SID。全局设备限制维持既有订阅及来源 IP 的去重语义，同一 IP 同时走两个监听只占一次；两路各自的在线明细仍可独立展示。
- **计费**先按上报修订校验曾授权的订阅并取该修订保存的实例倍率，动态时段倍率沿用首次入账时的取值，再将已计费的增量汇入现有服务器／订阅账本。可靠重试的批次保留 `Idempotency-Key`、原实例、原载荷；同一批次重放必须得到原收据，载荷冲突按既有语义报错。新实例的收据命名空间包含 server 和 listener。迁移已有实例时持久保留原类型收据命名空间映射，使同一笔旧批次在带／不带 ID 的兼容请求间重试也只记一次。只对对应原实例使用该映射。节点为每个不可变批次只生成一次 ID，保留原监听 ID、原配置修订及原始载荷。后端提交 SQL 收据后以 `Idempotency-Key` 响应头确认该批次；没有对应确认时继续重试。
- **停用与删除**先停止新准入，旧代次携带原 ID 排空流和待确认账单；排空后再删配置或解除计费上下文。已入账批次按原命名空间查收据即可确认。移除监听时，活动配置和历史计费记录分别处理。`node_listener_accounts` 保留各修订的倍率和收据命名空间，`node_listener_grants` 保存该修订曾授权的订阅及其用户 ID。即使节点已重绑、删除或离线，已采集的尾账仍按旧修订结算。这两张表及 `node_traffic_report` 随数据库备份，迟到批次可能仍引用历史行。
- **订阅与 Edge**共用一个解析函数，输入节点的 server 和 listener，返回准确的一份协议配置。导出继续使用订阅节点自身的对外地址和端口，按既有客户端字段白名单生成路径、传输、证书 pin 和公钥。兼容模式才允许用旧协议类型唯一解析。找不到目标时跳过该条并记录可定位的错误；订阅 token、套餐的节点 ID 引用及客户端 URI 格式保持稳定。

## Polaris 运行时

将结构化身份 `(server_id, listener_id, protocol_type)` 从配置解析传到 supervisor、面板 client factory 和 controller。运行时及计数器的键取前两项，协议工厂用类型选择实现。上游协议别名继续单独保存在 provider type。兼容旧面板的本地键使用独立命名空间，例如 `legacy/vless`，避免与实例 ID 混用。

先校验整代配置的 ID、证书策略、物理监听冲突和内层分流规则，再准备监听、发布用户并交接。重排不能交换计数器、用户、欠报批次或指纹；同 ID 改配置沿用该实例的待报计数器，旧代次排空时仍向原实例上报。配置修订切换时分别冻结批次，防止更换倍率后合并来自不同修订的字节。同一计数器只允许一个上报者取走待报增量；从旧类型键首次切到 ID 键时显式交接原实例的计数器与未确认批次。管理日志同时带类型和 ID，让操作者能定位冲突双方。

独立 TLS 监听按实例分开证书存储和 pin。迁移既有自签证书时复用旧证书文件和私钥，核对指纹后再切换路径。共同终止 TLS 的监听显式共享同一证书管理器和续期任务，向各成员 ID 发布同一 pin。Polaris 将共同终止 TLS 的托管证书放入同一原子发布代次，并为每个成员保留一份，使剩余成员在原证书持有者被移除后仍能读取同一证书。同类型绝不能据此推定两个隐式文件路径指向同一密钥。若两路已有不同 pin，要合并成一次 TLS 握手，须先明确选择证书并安排受影响客户端更新。

PPanel-node 以监听 ID 区分 Xray 入站标签、用户、证书路径和尾账。其独立入站可以运行多个同类型、不同端口的配置。多个配置争用同一个物理 socket 时，在启动候选配置前报出冲突；需要同 TCP 端口分流时使用 Polaris。

实例模式下，两种 agent 均在配置文件旁的 `traffic-outbox/` 按面板地址与 server ID 隔离持久化批次。目录要可写，容器需要挂载持久卷。成功落盘的批次在重启后也可发往已移除监听的原接口。进程被强杀前尚在转发层内存、未被采集落盘的字节不属于已持久化批次。

## 发布与验收

1. **后端先扩展**。部署包含 `03026_listener_identity` 的后端及 worker。未开启的服务器继续使用原协议键。首次在管理端对一台既有服务器开启实例模式时，先按原配置保存一次；后端在同一事务中分配 ID 并按规范化协议类型回填已有节点绑定，随后才能添加第二个同类型监听。无法唯一匹配时回滚该服务器的整次修改，返回冲突和待处理节点。后台与旧节点共存期间，先升级完所有后端副本。
2. **升级管理端和节点软件**。让单协议服务器先使用新链路，核对订阅输出、自签指纹、用户数、流量和设备数。收集成功应用的配置版本及能力；旧 agent 运行的服务器继续保持兼容。旧后端二进制会忽略新 JSON 字段，进入实例模式前需要先完成所有后端副本的升级。
3. **逐台开放重复协议**。先验证示例中的两个 VLESS，随后开放其他可分流组合。回退时先排空新增实例、重绑或移除引用，确认每种协议重新唯一且剩余监听保留原类型证书槽位后，带当前修订显式切回兼容模式。服务端在能力协商响应中用 `X-PPanel-Listener-Rollback` 确认新的回退修订，历史 v2 尾账路径继续有效。一个已退役监听占用过的 v1 收据命名空间不能转给回退后新建的同类型监听；需要重建时在实例模式下分配新 ID，迟到的旧批次仍使用原命名空间。回滚到会丢弃 ID 的旧后端须恢复匹配的数据备份。
4. **验收门槛**。覆盖 JSON/Protobuf、新旧两端四种搭配、管理端陈旧写入、迁移重跑、跨服务器 ID 拒绝、不可判别组合拒绝且原代次继续服务。端到端用两个 VLESS 的独立用户及不同倍率核账，验证重复上报、跨切换重试、撤销用户、两路共用设备额度、独立及共享 pin、旧订阅 URL，以及热更新时原连接继续传输。

### 复验尾账

在后端仓库运行以下验收。计费测试使用 `PPANEL_LTS_TEST_POSTGRES_DSN`、`PPANEL_LTS_TEST_MYSQL_DSN` 或 `PPANEL_LTS_TEST_MARIADB_DSN` 指定可创建临时数据库的测试账号，分别验证已配置的数据库。真节点验收另需 PostgreSQL，并用 `PPANEL_TEST_POLARIS_BIN`、`PPANEL_TEST_PPANEL_NODE_BIN` 和 `PPANEL_TEST_LEGACY_NODE_BIN` 指向相应的可执行文件。

```sh
go test -race -count=1 -v ./internal/app -run '^Test(ListenerTailSettlement|LiveListenerAgents|LiveLegacyListenerAgent)$'
```

计费用例让旧监听和新监听复用同一个批次编号，在删除、同协议重建及调整倍率后并发重放，核对订阅用量、流量日志和按服务器分组的排行。真节点用例在面板提交收据后丢弃回包，移除监听并重启 agent，再检查来自磁盘的批次仍携带原监听、原 ID 和原载荷。依赖未配置的子用例显示为跳过。

### 当前实现的核对入口

- 后端的协议唯一性、编辑合并和订阅条目映射。[服务器模型](../../internal/module/network/entity/node/server.go) · [管理端更新](../../internal/module/network/internal/adminserver/update_server.go) · [订阅渲染](../../internal/module/subscription/internal/render/adapter.go) · [Edge manifest](../../internal/module/network/internal/edge/manifest.go)
- 授权范围、流量收据和指纹回写。[用户列表](../../internal/module/network/internal/serverapi/get_server_user_list.go) · [流量去重](../../internal/module/network/internal/trafficagg/identified.go) · [状态上报](../../internal/module/network/internal/serverapi/server_push_status.go)
- 改造前 Polaris 的协议去重、计数器及状态客户端（`25cc692`）。[监听校验](https://github.com/HyperPteLtd/Polaris/blob/25cc692/internal/supervisor/listeners.go) · [运行时构建](https://github.com/HyperPteLtd/Polaris/blob/25cc692/internal/supervisor/runtime_create.go) · [心跳选择](https://github.com/HyperPteLtd/Polaris/blob/25cc692/internal/supervisor/bootstrap.go)
