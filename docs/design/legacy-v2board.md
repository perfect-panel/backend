# 在原 V2Board 数据库上启动 PPanel

`Legacy.Mode: v2board` 适用于 MySQL/MariaDB 上的原版 V2Board 1.7.x 和 wyx2685 分支。第一次启动读取旧表，在同一数据库创建 PPanel 的原生表、导入数据并校验。之后用同一个 PPanel 进程和端口服务两套客户端。未配置模式的普通 PPanel 安装沿用原生 API。

## 配置与切换

先在旧站数据库的**备份副本**上演练。正式切换时暂停旧面板、队列、定时任务及节点写入，排清待处理的支付回调，然后启动 PPanel。数据库快照和 PPanel 的迁移锁不会阻止旧应用在快照之后继续写入。

在现有 `etc/ppanel.yaml` 内填写原库连接，配置 PPanel 使用的 Redis、JWT 等常规设置。时区使用旧站的业务时区。MySQL 连接参数应使用 MySQL 驱动支持的格式。示例中的 Redis、数据库密码与 JWT 配置应按部署环境另外填写。

```yaml
AppLocation: Asia/Shanghai
Database:
  Driver: mysql
  Addr: "127.0.0.1:3306"
  Dbname: v2board
  Username: ppanel
  Config: "charset=utf8mb4&parseTime=true"
Legacy:
  Mode: v2board
  V2Board:
    SettingsFile: /etc/ppanel/legacy/v2board.php
```

运行 `ppanel run --config etc/ppanel.yaml`。数据库账号需能在该库执行 PPanel 原生迁表及导入。Redis 建议分配独立数据库或项目前缀，保留原实例的旧站缓存和队列。把原订阅域名、路径和节点 API 转发到 PPanel 端口。`SettingsFile` 读取旧站的 PHP 配置字面量，也接受以 `.json` 结尾的等价配置对象；其中包含订阅路径、订阅域名、发件配置和节点令牌等数据库之外的信息。不要执行原站 PHP 来解析配置。

## 首次启动、失败与重启

1. 进程在启动 HTTP、Asynq 和 scheduler 前用专用连接取得数据库命名锁。读取旧表的一致性快照并进行转换预检。在任何原生 DDL 前检查目标表名冲突（含历史迁表曾删除或重命名的表）。同名业务表、缺列、不支持的分支及无法保留的凭据会阻止导入。
2. 预检通过后写入独立表 `ppanel_legacy_v2board` 的准备状态，然后执行当前 PPanel 二进制内置的结构迁移。这些 DDL 可能已经独立提交。原生 `schema_migrations` 的 dirty 状态沿用 PPanel 的故障处理流程。
3. 一个 InnoDB 事务写入业务数据、核对结果、保存兼容配置与旧节点映射，并将日志置为 `complete`。转换器保留源用户的固定订阅 token 与 UUID。核验覆盖钱包、订阅、价格、节点可见性和订单等 69 项。失败会回滚本次业务写入；已建的原生表和准备记录留下供下次启动使用。原生管理员初始化发生在导入之后，使用源站管理员登录。
4. 只有成功导入才能进入常规启动。重复启动直接加载已提交的兼容配置，无需旧 PHP 文件，也不会覆盖迁移后新增的业务数据。关闭模式会撤下旧用户和节点 API，原生服务继续使用已迁移的数据及订阅路径。

部署者应查看预检中的阻断代码。如业务允许某项差异，可在 `Legacy.V2Board.Accept` 中填写相应代码或 `代码:旧记录ID`。例如多个付款类型不能自动推导时，可以通过 `Legacy.V2Board.payments.epay_types` 按旧支付 ID 配置。旧订阅使用一次性或限时凭据时会报告 `subscribe-otp`，接受后这部分用户需重新复制固定订阅链接。保留旧表只保留了切换时的数据，PPanel 开始收款后回退需要单独核对变化的交易、余额及流量。

## 兼容入口

在后端仓库运行 `./script/generate-swagger.sh`，即可生成独立的 `build/swagger/v2board.json`。总文档 `ppanel.json` 也收录这些操作，标签为 `v2board`。合入 `main` 后，Swagger 同步工作流会将分组文件发布到前端文档仓库的 `docs/public/swagger/v2board.json`。

文档列出兼容模式的固定路由。自定义订阅路径是 `GET /api/v1/client/subscribe` 的部署别名；只有迁移时配置了旧节点令牌，才会注册 UniProxy 和 V2Node 节点接口。用户接口接受登录返回的 `auth_data`，可以放在 `Authorization` 请求头，也可以通过 `auth_data` 参数传递。节点接口使用查询参数 `token` 传旧节点令牌，订阅下载使用用户的订阅 token。旧客户端的 POST 表单在 Swagger 中按表单参数展示，也可用相同字段名提交 JSON。

| 用途 | 入口与行为 |
|---|---|
| 订阅 | 原站配置的固定路径（默认 `/api/v1/client/subscribe?token=…`）使用 PPanel 的订阅分发器。兼容模式同时接受已导入的自定义路径与默认的 V2Board 路径，即使之后调整原生订阅路径。保留旧域名的 DNS、证书与代理规则。订阅内容由 PPanel 的客户端模板生成。 |
| 旧客户端 | 注册适配器列出的 `/api/v1/guest/comm/config`、`/api/v1/passport/…` 和 `/api/v1/user/…` 方法，覆盖登录、订阅、套餐、订单等。旧客户端重新登录后使用 PPanel 会话。受保护入口校验该会话，支付使用原生订单鉴权和幂等机制。尚未结账的草稿在项目 Redis 中保留两小时；取消后不能再付款，Redis 丢失草稿时需要重新下单。已创建的订单以数据库状态为准。 |
| 旧节点 | `/api/v1/server/UniProxy/{config,user,push,alive,alivelist}` 和 `/api/v2/server/config`。节点使用原来的令牌和编号，服务端按来源类型与编号查映射。配置/用户列表支持旧缓存校验，用户列表支持 MessagePack。 |
| 范围 | 没有移植旧管理后台及旧支付网关回调。已导入的 EPay 渠道起初停用，核对商户配置和回调后再启用。邀请和流量日志等部分旧用户接口只提供有限兼容。旧节点缺少不可变批次标识时，流量重试沿用其旧语义。 |

代码位于 `internal/app/migration/v2board`、`internal/infra/v2boardcfg` 及 `internal/transport/http/v2board`。源读取、转换、独立验证和协议编码移自本地 v2b2ppanel 工具。兼容请求在进程内进入原生 Hertz 路由，使用原请求的连接与代理信任规则，不额外开 HTTP 监听端口。节点令牌在兼容记录中保存为摘要。转换时源快照与验证数据驻留内存，大库应使用相近规模副本测量内存和停机窗口。

## 验证

`go test ./internal/transport/http/routes ./internal/transport/http/v2board` 验证开关、固定订阅路径、认证和节点协议。`go test -v ./internal/app/migration/v2board` 可从 `PPANEL_LTS_TEST_MYSQL_DSN`、`PPANEL_LTS_TEST_MARIADB_DSN` 连接测试服务。测试在随机命名的独立数据库内加载两种旧结构，验证冲突预检、事务回滚、并发首次启动、源凭据保留和重启跳过导入。测试账号须能建立并删除临时数据库。
