# 代理打包器实施规格

- 状态：可开工（implementation-ready）
- 日期：2026-11-16
- 地图：[#1 代理打包器](https://github.com/jeefyang/fnos_daili/issues/1)
- 决议来源：T1 #7、T2 #4、T3 #9、T4 #6、T5 #3、V1 #10
- 事实来源：docs/research/watchcow-fpk-generation.md、docs/research/fnos-fpk-and-embedding.md、docs/research/install-chain-verification.md、docs/research/watchcow-cgi-entry.md、docs/research/gateway-verification.md

本规格把已经拍板的决议固化成实现契约。实现会话按本文件开工，不需要再回头问“为什么”。

## 0. 一句话架构

一个装在飞牛上的 **托管台**（appname 固定为 `daili.manager`，run-as root，只监听 Unix socket，入口走 `index.cgi`），提供四步向导；用户填写目标 `scheme://host[:port]`、显示名、appname 等信息后，托管台在本地生成一个**独立的代理 fpk**（run-as package，内嵌通用反代二进制和烤入的 config.json），通过 `appcenter-cli install-fpk -v <volume> <fpk>` 安装；代理应用监听一个独立 TCP 端口（20000–29999），入口直接指向 `http://<fnos-host>:<port>/`，不经过 CGI。

## 1. 范围与非目标

### 1.1 v1 必须做到

- 任意 HTTP(S) 的 `scheme://host[:port]` 目标；host 可以是 IPv4、域名、IPv6 字面量。
- 新建、编辑、删除、重装、升级、回滚一个代理应用。
- 默认反代模式；可选直连模式（302）。
- 托管台界面完成四步：目标 → 应用信息 → 入口与高级 → 生成并安装。
- 生成物可下载；安装失败可重试；升级失败可用上次可用包回滚。
- 托管台状态持久化，重启后与 `appcenter-cli list` 对账。
- 代理默认仅管理员可见；可选 HTTP Basic Auth；反代目标默认拦截回环/链路本地等地址。
- 托管台入口走 CGI；代理应用入口是独立 TCP 端口（20000–29999），整站位于该端口根路径。

### 1.2 v1 明确不做

- Docker/Compose 集成、watchcow label 兼容、容器生命周期同步。
- 非 HTTP(S) 协议（SSH/RDP/裸 TCP）。
- 统一网关 `/app/<appname>` 入口（未验证可用，不再是产品入口）。
- HTML 响应体重写、绝对 URL 改写、CSP 改写。
- 自动抓取 favicon 只在用户点按“从站点获取”时出站一次，“从图标库获取”同样只在点按时出站；上传接受 PNG/JPEG/WebP/BMP/GIF/ICO 并统一转成 PNG，缺省用内置默认 64/256 图标。
- 批量导入导出、模板、多目标一次生成。
- 实时健康检查、访问统计、自动失败重启。
- 托管台自身的 WebSocket（CGI 不支持 Upgrade）；代理应用在独立端口上支持 WebSocket。
- 公网发布、DDNS、证书申请、企业 SSO/OIDC/多租户。

## 2. 术语与不变量

术语以 GLOSSARY.md 为准；下面是实现必须守住的不变量。

1. 一个代理应用 = 一个目标 + 一个 appname + 一个入口。反代/直连在创建时二选一。
2. appname 是包身份；首次安装后不可更改。改名 = 删除后新建。
3. 包内 `config.json` 是运行时唯一配置源；托管台状态是编辑源。任何字段变化 = 重新生成 + 重装。
4. 代理入口使用独立 TCP 端口，范围 `20000–29999`；托管台入口不使用 TCP 端口。
5. 代理入口 URL 是 `http://<fnos-host>:<port>/`，设置入口路径时为 `http://<fnos-host>:<port><path>/`；不是目标地址，也不带 CGI 前缀。
6. 托管台进程只监听 Unix socket；不监听 TCP；不信任任何客户端提供的 `X-Trim-*` 管理员头。
7. 安装/卸载/启动/停止/状态查询全部通过 `appcenter-cli`；`install-fpk` 退出码 0 不等于成功，必须看输出标记和 `list/status`。
8. 代理应用 run-as package；托管台 run-as root（只有它需要调 CLI）。
9. fpk 的 `install_type` 留空，由 `-v <volume>` 选择安装卷；不再写 `install_type=root`（V1 实测空值 + `-v` 可用；T1 的该行作废）。
10. 不在日志、错误页、API 响应里出现目标上游细节、认证口令、Cookie、Authorization。

## 3. 运行时拓扑

### 3.1 托管台

- appname：`daili.manager`（保留名，用户不能给代理应用起这个名）。
- 入口：`daili.manager.main`，`url=/cgi/ThirdParty/daili.manager/index.cgi/`，`type=iframe`，`all_users=false`，`no_display=false`。
- 进程：`${TRIM_APPDEST}/bin/manager`。
- 模式：
  - `--mode serve`（默认）：常驻，监听 `${TRIM_PKGVAR}/manager.sock`，权限 0660（与 watchcow 一致，供 Web 服务器用户连接；目录 0755，日志与状态文件仍 0600）。
  - `--mode cgi`：由 `${TRIM_APPDEST}/ui/index.cgi` 调用，把 CGI 请求反向代理到 manager.sock。
- 数据目录：`${TRIM_PKGVAR}`，权限 0700；state、packages、build、日志、CSRF token 都在这里。
- 不监听任何 TCP 端口。

### 3.2 代理应用

- appname：用户填写，3–32 位，正则 `^[A-Za-z0-9][A-Za-z0-9._-]*$`。
- 入口：`<appname>.main`，`url=<path>/`（未设置路径时为 `/`），`port=<port>`，`type=url`（默认）或 `iframe`，`all_users=false`（默认，可改 true），`no_display=false`（默认，可改 true）。
- 端口：托管台生成时从 `20000–29999` 分配，写 manifest `service_port` 与 `ui/config.port`；首次分配后不可改，改端口 = 删除后新建。
- 进程：`${TRIM_APPDEST}/bin/proxy`，run-as package。
- 模式：`--mode serve --listen 0.0.0.0:<port>`：常驻，监听独立 TCP 端口；HTTP/1.1 与 WebSocket Upgrade 都支持。
- 配置：安装时把 `${TRIM_APPDEST}/config.json` 复制到 `${TRIM_PKGVAR}/config.json`（0600）；守护进程读后者，缺失时回退前者。
- 端口不进 `config.json`；运行时以启动参数的 `--listen` 为准。

### 3.3 请求路径

```
浏览器
  -> http://<fnos-host>:<port>/<target-path>?<query>
  -> proxy --mode serve 反代到目标（reverse）或返回 302（direct）
```

飞牛桌面是 HTTPS，点击代理入口是顶层导航到 HTTP 端口，不属于混合内容，也不会被拦截。代理端口是独立 origin，目标页面的绝对路径 `/static/app.js` 仍落在该端口根下，因此无需 HTML/绝对 URL 改写。

## 4. 数据模型

### 4.1 TargetSpec（托管台）

```go
type TargetSpec struct {
    ID             string     `json:"id"`
    AppName        string     `json:"appname"`
    DisplayName    string     `json:"display_name"`
    Description    string     `json:"description"`
    Version        string     `json:"version"`        // 默认 1.0.0
    TargetURL      string     `json:"target_url"`     // 规范化 origin
    Mode           string     `json:"mode"`           // reverse | direct
    EntryTitle     string     `json:"entry_title"`
    Path           string     `json:"path"`           // 入口路径，如 /admin；空表示根
    UIType         string     `json:"ui_type"`        // url | iframe
    Port           int        `json:"port"`           // 20000-29999，托管台分配
    AllUsers       bool       `json:"all_users"`      // 默认 false
    NoDisplay      bool       `json:"no_display"`     // 默认 false
    FileTypes      []string   `json:"file_types"`     // 默认空
    InstallVolume  string     `json:"install_volume"` // 默认 default-volume
    SkipTLSVerify  bool       `json:"skip_tls_verify"`// 仅 reverse + https
    AllowLoopback  bool       `json:"allow_loopback"` // 仅 reverse
    LanDirect      bool       `json:"lan_direct"`     // 仅 reverse；局域网直连原始地址
    DNSServer      string     `json:"dns_server,omitempty"` // 仅 reverse；留空用系统解析器
    BasicAuth      *BasicAuth `json:"basic_auth,omitempty"`
}

type BasicAuth struct {
    Username     string `json:"username"`
    PasswordHash string `json:"password_hash"` // bcrypt cost 12；API 不返回
}
```

字段规则：

| 字段 | 规则 |
|---|---|
| `appname` | 3–32 字节；`^[A-Za-z0-9][A-Za-z0-9._-]*$`；不能是 `daili.manager`；首次安装后锁定 |
| `display_name` | 1–32 个 Unicode 字符，不能含换行 |
| `description` | 0–120 个 Unicode 字符，不能含换行；写 manifest 时转义 |
| `version` | `^[0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.-]+)?$`，最长 32；默认 `1.0.0` |
| `entry_title` | 1–32 个 Unicode 字符；默认等于 display_name |
| `path` | 入口路径，以 `/` 开头，空或 `/` 表示根；去掉尾部 `/`，拒绝 `//`、`.`/`..` 段、`#`；可带一个 `?query`（最长 256 字节，只允许 URL query 字符）；入口 `url` 为 `<path>/` 或 `/` 后接 `?<query>`，反代按原路径与查询转发 |
| `ui_type` | `url` 或 `iframe`；默认 `url` |
| `port` | `20000–29999`；托管台创建时分配，之后不可改；改端口 = 删除后新建 |
| `install_volume` | `^[A-Za-z0-9._-]+$`；默认取 `appcenter-cli default-volume`，失败回退 `1` |
| `target_url` | 见 §4.2；只接受 origin |
| `mode` | `reverse` 或 `direct`；默认 reverse |
| `basic_auth` | 仅 reverse；用户名 1–64 字节，密码 8–72 字节；direct 下出现即校验失败 |
| `skip_tls_verify` | 仅 reverse + https 有意义；http 下忽略 |
| `allow_loopback` | 仅 reverse；打开只放行回环，不放行链路本地/多播/端口拒绝 |
| `lan_direct` | 仅 reverse；局域网导航 302 到目标原始 IP/端口，外网仍反代；见 §7.6.1 |
| `dns_server` | 仅 reverse；空串 = 用系统解析器；非空必须是 IP 字面量（端口固定 53，不接受 `host:port` 或主机名）；该解析器同时用于目标拦截的解析与出站拨号，TLS SNI / 证书校验仍用原主机名 |

图标不属于 `ProxySpec`，而是 target 的可选附件：API 输入用 `icon_data`（base64 data URL，PNG/JPEG/WebP/BMP/GIF/ICO，≤2MB，≤16M 像素，任意尺寸按长边缩放到 256/64，非正方形居中透明留边，ICO 帧 ≥16×16；非 PNG 一律解码后转 PNG）或 `remove_icon`（二者互斥），输出用 `has_icon`。托管台在保存时把图统一按同样规则缩成 256 与 64 两档 PNG，存 state 的 `custom_icon_64` / `custom_icon_256`；生成包时替换内置图标。

`POST /api/favicon` 供“从站点获取”按钮使用：输入 `target_url`、`dns_server`、`skip_tls_verify`、`allow_loopback`（后三者缺省取表单/全局设置），托管台用与代理运行时相同的解析器、目标拦截和 TLS 策略访问目标，先读页面里的 web app manifest（`<link rel=manifest>`，取最大的 `icons[].src`），再读 `<link rel=icon|apple-touch-icon>`（按 `sizes` 从大到小），再试 `/apple-touch-icon.png`、`/apple-touch-icon-precomposed.png`，最后回退 `/favicon.ico`，用 `icon.NormalizeFavicon` 归一化。favicon 解码接受 PNG/JPEG/GIF/BMP/WebP/ICO：ICO 取最大帧，支持 PNG 帧与 32/24/8/4/1 位 BMP 帧（含 AND mask 透明），源图最小 16×16；放大与缩小都走同一套预乘 alpha 的 Mitchell 三次核（透明像素不参与插值，因此既无 CatmullRom 的亮边过冲，也没有把透明区 RGB=0 拖进轮廓的暗边，且不做 alpha 钳位，圆弧保持平滑过渡）。ICO 的 AND mask 始终生效：mask 置位的像素一律透明，即使 32 位帧的 alpha 通道写满了 255（有些编辑器只在 mask 里标透明），而 32 位帧 alpha 全零时按不透明处理、由 mask 决定形状。有些编辑器按 Windows `AlphaBlend` 的约定把 32 位帧存成预乘 alpha（白色边缘像素 alpha 26 会写成 RGB 38,38,38），照直通 alpha 读会得到一圈灰边；解码时按像素特征识别这类帧——软边像素的最大通道值 ≈ alpha（且不低于 64）占软边像素的 3/4 以上——识别到才反预乘（`C' = C*255/A`），直通 alpha 的帧（边缘保持 255,255,255,26）原样不动。成功返回 `{"icon_data": "data:image/png;base64,..."}`（256 档），前端把它当作待保存的 `icon_data`；找不到图标返回 404 `favicon_not_found`，网络/解析失败返回 502 `favicon_failed`。

### 4.2 目标规范化

输入先 trim。没有 scheme 时补 `http://`。解析后必须满足：

- scheme 只允许 `http` / `https`；
- 必须有 host；不能有 userinfo；
- 不能有 path（允许空或 `/`）、query、fragment；
- 端口 1–65535；省略时 http=80、https=443；
- IPv4 用点分十进制；IPv6 必须用方括号字面量；拒绝 zone（`%`）；
- 域名只接受 ASCII 标签（含 `xn--`），不接受下划线；末尾点可去掉；
- 规范化：scheme/host 小写；去掉默认端口；输出 `scheme://host[:port]`。

示例：

| 输入 | 规范化 |
|---|---|
| `192.168.1.10:8123` | `http://192.168.1.10:8123` |
| `https://Example.COM` | `https://example.com` |
| `http://[fd00::1]:8080/` | `http://[fd00::1]:8080` |
| `http://host/path` | 拒绝（有 path） |

### 4.3 代理 config.json

代理包内 `app/config.json`，安装时复制到 PKGVAR：

```json
{
  "schema": 1,
  "appname": "proxy.home.9f3a",
  "mode": "reverse",
  "target": "http://192.168.1.10:8123",
  "path": "/admin",
  "dns": "223.5.5.5",
  "tls": { "skip_verify": false },
  "guard": { "allow_loopback": false },
  "lan_direct": false,
  "basic_auth": {
    "username": "home",
    "password_hash": "$2a$12$....................................................."
  },
  "timeouts": {
    "dial": "10s",
    "tls_handshake": "10s",
    "response_header": "30s",
    "idle": "90s"
  }
}
```

- `schema`、`appname`、`mode`、`target` 必填；`appname` 只作身份标识，不再拼入口前缀；`mode` 只允许 `reverse`/`direct`。
- 端口不写进 `config.json`；由 `cmd/main` 的 `--listen` 传入，值来自生成时的分配。
- `dns` 可选，只在 reverse 出现；值是 IP 字面量，端口固定 53；缺省或空串用系统解析器。代理用它解析目标域名，也用它做目标拦截的地址解析；拨号连解析出的 IP，Host/SNI 仍是目标主机名。
- `path` 可选；有值时代理把浏览器导航到入口根路径的 302 跳到 `<path>/`，其余请求路径原样转发（与 watchcow 的 path 合并一致）。
- `basic_auth` 只在 reverse 出现；direct 出现即启动失败。
- `timeouts` 缺省用上面的值；解析失败即启动失败。
- 未知键忽略（向前兼容）。
- direct 模式忽略 `tls`/`guard`。
- 文件权限 0600。

### 4.4 托管台 state.json

路径 `${TRIM_PKGVAR}/state.json`，原子写：同目录临时文件 → `fsync` → `rename` → `chmod 0600`。

```json
{
  "schema": 1,
  "targets": [
    {
      "spec": {
        "id": "01J...",
        "appname": "proxy.home.9f3a",
        "display_name": "家里的 Home Assistant",
        "description": "通过代理访问 http://192.168.1.10:8123",
        "version": "1.0.0",
        "target_url": "http://192.168.1.10:8123",
        "mode": "reverse",
        "entry_title": "家里的 Home Assistant",
        "ui_type": "url",
        "all_users": false,
        "no_display": false,
        "file_types": [],
        "install_volume": "1",
        "skip_tls_verify": false,
        "allow_loopback": false,
        "lan_direct": false,
        "basic_auth": { "username": "home", "password_hash": "$2a$12$..." }
      },
      "runtime": {
        "state": "running",
        "installed_version": "1.0.0",
        "package_path": "/vol1/@appdata/daili.manager/packages/proxy.home.9f3a/1.0.0-1760000000.fpk",
        "last_known_good_path": "/vol1/@appdata/daili.manager/packages/proxy.home.9f3a/1.0.0-1760000000.fpk",
        "package_sha256": "...",
        "last_operation": {
          "id": "01J...",
          "kind": "install",
          "status": "succeeded",
          "step": "verify",
          "started_at": "2026-11-16T10:00:00Z",
          "finished_at": "2026-11-16T10:00:12Z",
          "error": ""
        },
        "last_error": "",
        "created_at": "2026-11-16T09:59:00Z",
        "updated_at": "2026-11-16T10:00:12Z"
      }
    }
  ]
}
```

`last_operation.kind`：`install`、`upgrade`、`reinstall`、`uninstall`、`rollback`、`start`。
`last_operation.status`：`running`、`succeeded`、`failed`、`interrupted`。
`runtime.state`：

| 状态 | 含义 |
|---|---|
| `draft` | 已保存，未安装 |
| `building` | 正在生成包 |
| `installing` | 已开始 install-fpk |
| `starting` | 应用中心显示 starting |
| `running` | list/status 确认 running |
| `installed_not_running` | 已安装但启动超时或 stopped |
| `uninstalling` | 正在卸载 |
| `failed` | 最近操作失败，包保留 |
| `broken` | 升级/回滚都失败，需人工处理 |
| `missing` | state 有记录，list 中不存在 |
| `uninstall_failed` | 删除时卸载失败，记录保留 |
| `unmanaged` | list 中存在、state 无记录，但 packages 目录有同名包；只读展示 |

状态机：

```
draft -> building -> installing -> starting -> running
                                  \-> installed_not_running
building/installing/starting -> failed
running -> uninstalling -> (删除记录) | uninstall_failed
running -> building (upgrade) -> ... -> running | failed -> rollback -> running | broken
running/installed_not_running -> missing (对账)
```

## 5. fpk 包结构

### 5.1 通用外壳

每个 fpk 是 gzip 压缩的 tar，包含：

```
manifest
ICON.PNG                 # 64x64 RGBA
ICON_256.PNG             # 256x256 RGBA
config/privilege         # JSON
config/resource          # JSON
app.tgz                  # 整个 app/ 目录的 gzip tar，根下直接是 ui/、bin/ 等
cmd/main                 # 0755
cmd/install_init         # 0755
cmd/install_callback     # 0755
cmd/uninstall_init       # 0755
cmd/uninstall_callback   # 0755
cmd/upgrade_init         # 0755
cmd/upgrade_callback     # 0755
cmd/config_init          # 0755
cmd/config_callback      # 0755
wizard/                  # 空目录，fnpack 要求
```

- 不写 `checksum` 以外的未知 manifest 字段。
- `checksum` = `md5(app.tgz)` 小写十六进制；由生成器写入。
- `app.tgz` 的根是 `app/` 的内容，**不是** `app/` 本身。即 `ui/config`、`bin/proxy`、`config.json`。
- `app.tgz` 内文件权限：二进制 0755，config.json 0600，ui 文件 0644，目录 0755。
- 外层 fpk 权限 0600；`manifest` 0644；`cmd/*` 0755。
- 所有路径用正斜杠；禁止 `..`、绝对路径、符号链接。

### 5.2 托管台包

```
app/
  ui/config
  ui/images/icon_64.png
  ui/images/icon_256.png
  bin/manager
```

- `bin/manager` 内嵌 Web 静态资源、代理二进制（`proxy-linux-amd64` 或 `proxy-linux-arm64`）、默认图标。
- 托管台不需要 `app/config.json`。
- `ui/index.cgi` 不在包里，由 `cmd/install_callback` 写入。
- `config/privilege`：`{"defaults":{"run-as":"root"}}`。
- `config/resource`：`{}`。
- manifest：

```ini
appname=daili.manager
version=1.0.0
display_name=代理打包器
desc=为任意 HTTP(S) 目标生成并安装代理应用
platform=x86
source=thirdparty
maintainer=fnos_daili
distributor=fnos_daili
os_min_version=0.9.0
desktop_uidir=ui
desktop_applaunchname=daili.manager.main
ctl_stop=true
checkport=false
checksum=<md5(app.tgz)>
```

- `ctl_stop=true`：托管台是没有 `service_port` 的守护型应用，应用中心据此提供启停并调用 `cmd/main`。
- `cmd/install_callback` 只写 `ui/index.cgi`；写入时把 `TRIM_APPDEST`/`TRIM_PKGVAR` 展开成绝对路径烤进脚本（与 watchcow 的 `install_callback` 一致），不依赖 CGI 环境是否导出这两个变量。shim 在每次请求时检查 `manager.sock`，不存在就 `nohup manager --mode serve` 拉起守护进程，再 exec `--mode cgi`。这样即使 appcenter 没有自动 start，第一次打开界面也能用；`manager serve` 发现 socket 已有活进程时直接退出 0，不产生第二实例。
- 不写 `service_port`、`install_type`、`arch`。
- `platform` 由构建目标决定：amd64→`x86`，arm64→`arm`。v1 只发 x86 包；ARM 构建同流程另编。

### 5.3 代理包

```
app/
  ui/config
  ui/images/icon_64.png
  ui/images/icon_256.png
  bin/proxy
  config.json
```

- `config/privilege`：内容为 `run-as: package`，但必须按 fnOS 模板写成四空格缩进的多行 JSON，不能写成 minified：
  ```json
  {
      "defaults":
      {
          "run-as": "package"
      }
  }
  ```
  生成器与该文件的逐字节校验都以这个形状为准；社区有 minified 被应用中心拒绝的记录。
- `config/resource`：`{}`（单行，无尾随换行）。
- manifest 样例（`appname=proxy.home.9f3a`，`display_name=家里的 Home Assistant`，目标 `http://192.168.1.10:8123`）：

```ini
appname=proxy.home.9f3a
version=1.0.0
display_name=家里的 Home Assistant
desc=通过代理访问 http://192.168.1.10:8123
platform=x86
source=thirdparty
maintainer=fnos_daili
distributor=fnos_daili
os_min_version=0.9.0
desktop_uidir=ui
desktop_applaunchname=proxy.home.9f3a.main
service_port=20001
checkport=false
checksum=<md5(app.tgz)>
```

- 写 `service_port=<port>`；`port` 必须是 20000–29999。
- 不写 `install_type`、`arch`。
- `desc` 不能含换行；如果用户描述有换行，替换为空格。`desc` 支持 HTML；托管台的版本摘要用 `<br>` 分隔，应用中心按 HTML 渲染为多行。
- 入口 `url` 为 `/`，设置入口路径时为 `<path>/`，带查询时再拼 `?<query>`；`port` 写十进制端口字符串。
- 图标：target 有自定义图标时用 `custom_icon_64/256`，否则用内置默认 64/256；`ui/config` 的 `icon` 固定 `images/icon_{0}.png`，`{0}` 原样写，由飞牛按 DPI 代入 64/256。
- 图标只做「按长边缩放到 256 + 居中补成正方形」两件事（非正方形留透明边，保证整张图都在），不画圆角、不抠图、不铺底色，圆角完全交给显示方（飞牛桌面 / 托管台预览用 CSS `border-radius`）：内置默认图标是铺满整块的不透明方形图（`tools/gen-icons` 不再绘制圆角、不产生透明像素），用户上传与抓取的图标保留源图自带的 alpha，原样交给飞牛合成。

### 5.4 app/ui/config

托管台：

```json
{
  ".url": {
    "daili.manager.main": {
      "title": "代理打包器",
      "icon": "images/icon_{0}.png",
      "type": "iframe",
      "protocol": "http",
      "url": "/cgi/ThirdParty/daili.manager/index.cgi/",
      "allUsers": false,
      "noDisplay": false
    }
  }
}
```

代理：

```json
{
  ".url": {
    "proxy.home.9f3a.main": {
      "title": "家里的 Home Assistant",
      "icon": "images/icon_{0}.png",
      "type": "url",
      "protocol": "http",
      "port": "20001",
      "url": "/",
      "allUsers": false,
      "noDisplay": false
    }
  }
}
```

- 入口 key 必须等于 `desktop_applaunchname`，否则 fnpack/应用中心可能拒绝；V1 证明应用中心不校验跨文件一致，所以生成器必须自己校验。
- 代理入口 `port` 必须等于 manifest 的 `service_port`；`url` 为 `/`。托管台入口不写 `port` 字段（不是空串）；`url` 为 CGI 路径。
- `protocol` 写 `http`：代理端口不启 TLS；飞牛桌面 HTTPS 跳 HTTP 是顶层导航。
- `allUsers` 默认 false；`noDisplay` 默认 false。
- 只有 `file_types` 非空时才写 `fileTypes` 数组；默认不写。
- 不写 `control`（v1 不暴露应用控制权限）。

### 5.5 cmd 脚本

所有脚本用 `#!/bin/bash`，`set -u`，不依赖外部工具（除 `kill`/`sleep`/`mkdir`/`chmod`/`rm`/`seq`/`cat`/`cp`/`nohup`）。失败退出码非 0；stdout/stderr 写应用中心日志。

`cmd/main`（代理版；manager 版换成 `daili.manager`/`manager`/Unix socket，不监听 TCP）：

```bash
#!/bin/bash
set -u
APP="proxy.home.9f3a"
PORT="20001"
DESK="${TRIM_APPDEST:-/tmp/$APP}"
VAR="${TRIM_PKGVAR:-/tmp/$APP-var}"
PID="$VAR/$APP.pid"
LOG="$VAR/$APP.log"

start() {
  mkdir -p "$VAR" || exit 1
  chmod 700 "$VAR"
  if [ -f "$PID" ] && kill -0 "$(cat "$PID")" 2>/dev/null; then
    exit 0
  fi
  rm -f "$PID"
  if [ -f "$DESK/config.json" ]; then
    cp -f "$DESK/config.json" "$VAR/config.json"
    chmod 600 "$VAR/config.json"
  fi
  nohup "$DESK/bin/proxy" --mode serve --listen "0.0.0.0:$PORT" --config "$VAR/config.json" \
    >>"$LOG" 2>&1 &
  echo $! >"$PID"
  chmod 600 "$PID"
  for _ in $(seq 1 50); do
    if ! kill -0 "$(cat "$PID")" 2>/dev/null; then break; fi
    if (echo >"/dev/tcp/127.0.0.1/$PORT") 2>/dev/null; then exit 0; fi
    sleep 0.1
  done
  exit 1
}

stop() {
  if [ -f "$PID" ]; then
    kill "$(cat "$PID")" 2>/dev/null || true
    for _ in $(seq 1 50); do
      kill -0 "$(cat "$PID")" 2>/dev/null || break
      sleep 0.1
    done
    kill -9 "$(cat "$PID")" 2>/dev/null || true
    rm -f "$PID"
  fi
  exit 0
}

status() {
  if [ -f "$PID" ] && kill -0 "$(cat "$PID")" 2>/dev/null; then
    exit 0
  fi
  exit 3
}

case "${1:-}" in
  start) start ;;
  stop) stop ;;
  status) status ;;
  *) exit 1 ;;
esac
```

- 端口在生成时写死进 `cmd/main`；运行时以 manifest `service_port` 为准由应用中心分配，二者必须一致。
- `start` 用 pid 判活，再以 TCP 连接探测端口就绪；`status` 只按 pid，返回 0/3。
- 日志追加写；单文件超过 5MB 由 manager/proxy 自己轮转（保留 3 份）。

`cmd/install_callback`：

- 代理包：`#!/bin/bash` + `set -u` + `exit 0`；不再写 `ui/index.cgi`。
- 托管台包：写 `ui/index.cgi`，exec `<TRIM_APPDEST>/bin/manager --mode cgi --socket <TRIM_PKGVAR>/manager.sock`，并 `chmod 755`；两个路径在 install_callback 执行时展开并写死，脚本运行期不再读 `TRIM_*`。

`install_init`、`uninstall_init`、`uninstall_callback`、`upgrade_init`、`upgrade_callback`、`config_init`、`config_callback` 一律 `exit 0`，不删除用户数据；卸载时 PKGVAR 由应用中心清理。

注意：托管台的 `ui/index.cgi` 不在 `app.tgz` 里，必须由 `install_callback` 写入；升级后 `install_callback` 会重写，保证路径与当前包一致。

## 6. CGI 契约（托管台）

代理应用不走 CGI；本节只描述托管台。`cmd/manager --mode cgi` 与通用 `proxy --mode cgi --socket <path>` 共用同一套 handler：

1. 用 `net/http/cgi.Serve` 包一个 `http.Handler`。
2. Handler 在 `r.URL.Path` 中找第一个 `/index.cgi`，要求其后为空或以 `/` 开头；截掉包括 `index.cgi` 在内的前缀；剩余为空时补 `/`。这样既接受 `/index.cgi/...`，也接受 fnOS 实际的 `/cgi/ThirdParty/<appname>/index.cgi/...`。
3. 把请求体原样流式转发到 Unix socket；不预读、不限 body 大小。
4. 连接 socket 超时 5s；失败返回 503 通用页，带 `X-Request-Id`。
5. 如果 `Upgrade` 头非空或 `Connection` 含 `upgrade`：返回 501，不尝试转发。
6. 响应头原样回传（反代层已处理 Location/Cookie/安全头）；CGI 层不额外加 `Content-Length`。
7. `REMOTE_ADDR` 由 CGI 提供；反代层用它填 `X-Forwarded-For` 的第一个值。
8. 不读取 `X-Trim-*` 作为身份；CGI 层只负责转发。

托管台的 socket 是 `manager.sock`；501 换成普通 502（托管台不需要 WS）。代理应用在独立 TCP 端口上处理 Upgrade，不走本节。

## 7. 代理运行时

### 7.1 启动校验

`proxy --mode serve` 启动时：

- 读 `--config`，缺省 `$TRIM_PKGVAR/config.json`，再缺省 `$TRIM_APPDEST/config.json`；权限必须 0600，否则拒绝启动。
- 校验 `schema=1`、`mode`、`target`；direct 模式下出现 `basic_auth` 拒绝启动。
- 解析 target；执行一次目标拦截检查（DNS 失败只记 warning，不阻止启动；混合结果拒绝）。
- 以 `--listen 0.0.0.0:<port>` 监听独立 TCP 端口；端口来自生成时的分配，启动失败即退出非 0。
- 写日志 `$TRIM_PKGVAR/proxy.log`（0600），包含启动、配置摘要（不含口令/哈希）、监听地址。

### 7.2 reverse 模式

使用 `httputil.ReverseProxy`，不用 `NewSingleHostReverseProxy` 的默认 Director；用 `Rewrite`：

1. 复制入站 URL；scheme/host 换成 target；path/query 原样。
2. `out.Host = target.Host`（Host 与 SNI 都是目标）。
3. 清空客户端传入的 `Forwarded`、`X-Forwarded-For`、`X-Forwarded-Host`、`X-Forwarded-Proto`。
4. 设 `X-Forwarded-For` = 客户端 IP（TCP 连接的 `RemoteAddr`）；`X-Forwarded-Host` = 入口 Host；`X-Forwarded-Proto` = 入口是 HTTPS 则 `https`，否则 `http`。
5. 删除 hop-by-hop 头：`Connection` 列出的每个头、`Proxy-Connection`、`Keep-Alive`、`Proxy-Authenticate`、`Proxy-Authorization`、`Te`、`Trailer`、`Transfer-Encoding`、`Upgrade`。
6. `Transport`：
   - `DialContext` 先做目标拦截（§7.5），再拨号；超时 10s。
   - `TLSHandshakeTimeout=10s`；`ResponseHeaderTimeout=30s`；`IdleConnTimeout=90s`；`ForceAttemptHTTP2=true`；`DisableCompression=true`。
   - TLS 默认校验系统根；`skip_verify=true` 时 `InsecureSkipVerify=true`，只对 https 目标生效。
7. `FlushInterval=-1`（每次写后 flush）；`ErrorHandler` 返回 502 通用页；`ErrorLog` 丢弃到自定义 logger。
8. 不设总超时；不限制请求/响应 body；不二次压缩；`WriteTimeout=0`，`ReadHeaderTimeout=10s`，`IdleTimeout=90s`。
9. `ModifyResponse`：
   - `Location`：解析；相对路径原样；绝对/协议相对且 origin 等于 target 时，改写为 `entryPrefix + path + query + fragment`；同主机但协议不同（如 `http` 目标返回 `https://` 跳转）时不透传绝对地址，改为 502 提示页（HTTP 目标提示改成 `https://…` 并勾选“跳过证书校验”，HTTPS 目标提示检查目标地址）；其他 origin 原样。
   - `Set-Cookie`：删除 `Domain`；路径按 §7.3 加前缀；保留 `Secure`/`HttpOnly`/`SameSite`。
   - 删除 `Strict-Transport-Security`、`Alt-Svc`、`Public-Key-Pins`、`Public-Key-Pins-Report-Only`。
   - 请求头 `Origin` 等于入口 origin 时改为 target origin；`Referer` 等于入口 origin 或以其开头时，把前缀换成 target origin。
10. 不重写 HTML/CSS/JS 响应体；不处理 `Content-Security-Policy`。

### 7.3 入口根路径与 Cookie Path

独立端口下 `entryPrefix = ""`，入口 origin 就是 `http://<fnos-host>:<port>`。

- Cookie `Path` 为空或 `/`：写 `/`。
- Cookie `Path` 以 `/` 开头：原样保留。
- 不合法的相对 Path：写 `/`。
- 永不加 CGI 前缀；托管台的 CGI 层仍按其自己的 `/cgi/ThirdParty/daili.manager/index.cgi` 处理（见 §8.1），二者不共用前缀。

### 7.4 direct 模式

- 收到请求后返回 `302 Found`。
- `Location = target + cleanPath(r.URL.Path) + "?" + r.URL.RawQuery`；query 为空不加 `?`。
- `cleanPath` 用 `path.Clean("/"+p)`，禁止 `//` 开头和 `..` 逃逸；不做 HTML 输出。
- 响应体为空；加 `Cache-Control: no-store`。
- 不套用目标拦截（浏览器直连，NAS 不出站）；不启用 Basic Auth（配置校验已拒绝）。
- 目标不可达时就是浏览器错误页，代理不探测。

### 7.5 目标拦截

只作用于 reverse 模式的出站拨号。默认拒绝：

| 范围 | CIDR |
|---|---|
| IPv4 未指定 | `0.0.0.0/8` |
| IPv4 回环 | `127.0.0.0/8` |
| IPv4 链路本地 | `169.254.0.0/16` |
| IPv4 多播 | `224.0.0.0/4` |
| IPv4 保留/广播 | `240.0.0.0/4`（含 255.255.255.255） |
| IPv6 未指定 | `::/128` |
| IPv6 回环 | `::1/128` |
| IPv6 链路本地 | `fe80::/10` |
| IPv6 多播 | `ff00::/8` |

放行：RFC1918（10/8、172.16/12、192.168/16）、IPv6 ULA（fc00::/7）、公网。

规则：

- IPv4-mapped IPv6 先归一化为 IPv4 再判断。
- 域名在创建时做一次 best-effort 解析（失败只警告）；每次拨号都重新解析；任一结果为拒绝地址即拒绝整个拨号（混合结果拒绝）。
- 端口拒绝：`20000–29999`、`5666`、`5667`；托管台当前不监听 TCP，未来若监听，其端口也加入拒绝表。
- `allow_loopback=true` 只额外放行 `127.0.0.0/8` 与 `::1/128`；链路本地/多播/未指定仍拒绝；端口拒绝仍生效。
- 拦截失败返回 502 通用页；日志只记 appname、request id、被拒类别（loopback/linklocal/port 等），不记解析出的 IP 列表到错误页。

### 7.6 Basic Auth

- 仅 reverse。配置里有 `basic_auth` 才启用。
- 在反代前校验：解析 `Authorization: Basic`；用户名常量时间比较；密码用 bcrypt 比较（cost 12）。
- 失败：401，`WWW-Authenticate: Basic realm="<appname>"`，空 body；日志只记 request id，不记用户名/口令/哈希。
- 成功：删除 `Authorization` 与 `Proxy-Authorization` 再转发。
- WebSocket 握手同样先校验 Basic Auth；失败返回 401，成功再交给 ReverseProxy 升级。
- 口令只以 bcrypt 哈希存 config.json 与 state.json；API 永不返回哈希。

### 7.6.1 局域网直连（lan_direct）

- 仅 reverse 且 `config.lan_direct=true`；直连模式忽略该字段。
- 只处理 GET 顶层导航（`Sec-Fetch-Mode: navigate`，旧浏览器退回 `Accept: text/html`）；API、静态资源、XHR、WebSocket 仍走反代。
- 访问者在局域网：请求 Host 是私网 IP、localhost、`.local` 或无点主机名，或远端 IP 是私网且非回环；否则（含 FN Connect 域名）继续反代。
- 局域网导航直接 302 到目标原始地址。目标是回环（localhost/127.0.0.1/::1）时，主机名替换为本次请求的 Host、端口保留目标端口：从 `http://192.168.123.200:20001` 打开会跳到 `http://192.168.123.200:3080`；其他目标（如 `192.168.123.1:8080`）原样跳转。路径与查询串保留，NAS 换 IP 不需重建。
- 302 在 Basic Auth 之后执行；目标拦截不参与（浏览器直接访问目标）；TLS 由浏览器校验，`skip_tls_verify` 不生效。
- 目标 host:port 与入口相同则不跳转，避免循环。

### 7.7 错误页与日志

- 错误页固定 HTML，含状态码、一句通用说明、`X-Request-Id`；不含 target、上游地址、头、堆栈。
- 访问日志：时间、appname、request id、method、path（不含 query）、status、耗时、bytes；不记 body、Authorization、Cookie、Set-Cookie。
- 上游错误详情只写 `proxy.log`（0600）；日志轮转 5MB × 3。
- 请求 id：16 位十六进制，响应头 `X-Request-Id` 必带。

## 8. 托管台 API

### 8.1 认证与 CSRF

- 托管台只通过 CGI 访问；依赖飞牛登录态，`allUsers=false` 只隐藏图标，不是鉴权。
- 不信任 `X-Trim-Userid`/`X-Trim-Isadmin`/`X-Trim-Username`。
- 启动时生成/读取 `$TRIM_PKGVAR/csrf.token`（32 字节随机，hex，0600）。
- `GET /` 设置 cookie `daili_csrf`：`HttpOnly; SameSite=Strict; Path=/cgi/ThirdParty/daili.manager/index.cgi/`，HTTPS 时加 `Secure`；HTML 里 `<meta name="csrf-token" content="...">`。
- 所有非 GET 请求必须：`X-CSRF-Token` 等于 token；`Origin` 或 `Referer` 的 host（忽略端口）等于请求 Host，或 `X-Forwarded-Host` 中的某一跳；否则 403。CGI 由 fnOS Web 服务器转发、`HTTP_HOST` 可能是回环地址时，若没有 `X-Forwarded-Host`，允许回环上游放宽来源检查并记日志；CSRF token 仍是主校验。
- API 不接受跨源；不加 CORS 头。
- 已知限制：知道入口 URL 的普通登录用户可访问托管台；v1 不额外做口令/角色。需要更强隔离时另开票。

### 8.2 端点

统一前缀 `/api`，JSON；错误：

```json
{"error":{"code":"validation_failed","message":"target_url: 只接受 origin"}}
```

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/health` | `{ok, version, cli_path, cli_ok}` |
| GET | `/api/targets` | 列表，含 spec 摘要 + runtime |
| GET | `/api/targets/{id}` | 单个；不含 password_hash |
| POST | `/api/targets` | 创建 draft；返回 id |
| PUT | `/api/targets/{id}` | 更新；appname 不可改；已安装则标记“需重新应用” |
| POST | `/api/targets/{id}/apply` | 生成并安装/升级；body `{"kind":"install"|"upgrade"|"reinstall"}`，默认按状态推断 |
| POST | `/api/targets/{id}/start` | 启动已安装应用并等 running；同步 |
| POST | `/api/targets/{id}/stop` | 暂停已安装应用；同步 |
| POST | `/api/targets/{id}/desktop` | 切换入口 `no_display`；body `{"hidden":bool}`；已安装则异步重装并返回 `operation_id`，草稿只保存 |
| POST | `/api/targets/{id}/delete` | 卸载并删记录；异步 |
| POST | `/api/targets/{id}/rollback` | 用 last-known-good 重装 |
| GET | `/api/targets/{id}/icon?size=64` | 返回 target 的自定义图标（PNG）；无自定义图标 404 |
| GET | `/api/default-icon?size=64` | 返回内置默认图标（PNG），用于表单预览 |
| GET | `/api/targets/{id}/package` | 下载当前 fpk（0600，Content-Disposition） |
| GET | `/api/packages?ids=a,b` | 把多个 target 的当前 fpk 打包成 zip 下载；重名自动加 `-N`，全部没有包时 404 |
| GET | `/api/apps/{appname}/icon` | 读已安装应用的图标（安装目录 `ui/images/*.png`，优先 256 档，回退 `ICON_256.PNG`/`ICON.PNG`）；无图标 404 |
| GET | `/api/targets/{id}/log?lines=200` | 返回脱敏后的最近日志 |
| POST | `/api/targets/{id}/test-target` | 测试连通性；不阻断保存；本机 LAN IP 会附带回环建议，HTTP 目标要求 HTTPS 时附 `needs_https` 与 `https_target` |
| POST | `/api/favicon` | 按需抓取目标的站点图标；返回 256 档 `icon_data`（data URL） |
| POST | `/api/icon-url` | 按需下载 http(s) 图片地址，返回 256 档 `icon_data`；走目标拦截，最大 20MiB |
| POST | `/api/icon-library` | 按显示名称/appname 在 dashboard-icons 查图标；返回 `{icon_data, slug}` |
| POST | `/api/icon-file` | 按 NAS 绝对路径读取并归一化图标；返回 `{icon_data, path}` |
| GET | `/api/nas-files?path=` | 浏览存储空间里的文件夹与图片；返回 `{path, parent, roots, entries}` |
| GET | `/api/appnames/check?appname=` | `{ok, reason}`；查 state + list |
| GET | `/api/volumes` | `appcenter-cli default-volume` + 常见卷 |
| GET | `/api/settings` | 全局设置 `{appname_prefix, appname_suffix, dns_server}` |
| PUT | `/api/settings` | 校验并保存全局前缀/后缀与默认 DNS；不改已创建 target |
| GET | `/api/network` | `{client_ip, lan, known}`；`lan` 未知时为 null |
| GET | `/api/operations/{id}` | 异步操作进度 |
| POST | `/api/import/preview` | 批量预检：body `{text?, targets?, install?, skip_probe?}`；返回 `{rows[], create, skip}`，不写 state |
| POST | `/api/import` | 批量创建/安装：同 body，`install` 默认 true；返回 `202 {id, status, total, items[], skipped[]}` |
| GET | `/api/import/{id}` | 批量任务进度 `{id, status, install, total, done, failed, items[], skipped[], started_at, finished_at}` |
| GET | `/api/export?ids=&icons=1` | 导出为单个 JSON 文件（附件下载）；`ids` 逗号分隔，缺省全部；`icons=0` 不嵌入图标 |
| GET | `/api/targets/{id}/export` | 导出单个目标，文件名 `daili-<appname>-<时间>.json` |

- `apply`/`delete`/`rollback` 立即返回 `202 {operation_id}`；进度写 state 的 `last_operation`，前端轮询直到终态再刷新列表。
- 批量导入的 JSON 形状：顶层是数组，或 `{"targets":[...]}`；每个对象的字段与 `POST /api/targets` 请求体一致（`target_url` 必填），示例见 `docs/examples/import-targets.json`。`text` 优先于 `targets`。
- 预检逐条跑同一套 `spec.NormalizeProxySpec`；appname 为空时按全局前缀/后缀 + display_name（或目标主机名）生成 `slug`，最多加 64 次数字后缀；与 state 或 `appcenter-cli list` 冲突、文件内重复、字段非法的行标 `skip` 并给出原因，其余标 `create`。预检不写任何东西。
- 执行时 `install=true`：整个批次持有全局 CLI 锁（§9.6），逐条先探测目标可达（reverse 模式，direct 跳过），不可达的保持 `draft` 并记失败原因，其余继续安装并轮询到 `running`；单条失败不中断后续条目，最终 `status=done`，`failed` 计数与每条的 `error` 可供前端展示。`install=false` 只建 draft，批次立即 `done`。
- 导入不改动托管台已管理的 target：appname 已在 state 里就跳过该行（要改请直接编辑那条），不改名也不覆盖。
- 系统里已装、但 state 里没有同名应用时，该行动作是「接管（adopt）」：导入后先把那个应用卸载，再用备份重新生成安装包装上，等价于一次重装。这是给“托管台重装了、代理应用还活着”的还原场景准备的；预览里逐行标出，不会静默接管。
- 端口：文件的 `port` 字段只在导入时用作偏好。托管台先试着绑这个端口，空闲就用它（还原后入口 URL 不变），被占用就在 20000–29999 里重新分配；超出范围的 port 直接判该行不合法。
- 设置：全量导出带 `settings` 块（appname 前后缀、默认 DNS）。导入时只有请求里 `restore_settings: true` 才应用它，且先生效再规划 appname；默认不动当前设置。
- 图标字段 `icon`：base64 data URL，或 NAS 上的绝对路径（`file://` 前缀可省）；相对路径直接拒绝，路径文件超过 20MiB 或超过 32M 像素拒绝，走 `icon.NormalizeLocal`（PNG/JPEG/WebP/BMP/GIF/ICO）。图标不合法只跳过该行，原因写进预览。
- 导出文件 `{schema:1, exported_at, targets:[...]}`，每条的字段与导入接受的一致；默认把自定义图标以 256 档 PNG 的 data URL 写进 `icon`，并标 `icon_source: custom|default`；`basic_auth` 导出 `{username, password_hash}`（bcrypt），因此导回后口令保持原样，导出文件本身含口令哈希，按敏感文件保管。`port`/`state` 只作参考，导入时端口一律重新分配。
- `settings` 的 prefix/suffix 各 ≤16 字节、合计 ≤24，只允许 ASCII 字母数字 `._-`；prefix 非空时首字符必须是字母或数字；用 `prefix+"app"+suffix` 过一遍 appname 校验。保存只影响新建时建议，已创建的 appname 已锁定。`dns_server` 是新建应用时预填的默认解析器（空 = 系统），只影响之后新建或重新保存的 target，不自动重装已装应用。
- `network` 从 `X-Daili-Client-IP`（CGI shim 写入）→ `X-Forwarded-For` → `X-Real-IP` → `RemoteAddr` 取第一个合法 IP；私网/回环/链路本地为 `lan=true`，公网为 `false`，取不到为 null。仅用于入口提示，不参与鉴权。
- `test-target` 用同一目标拦截；请求体可带 `dns_server`（该目标表单里的值）与 `allow_loopback`，缺省回退全局设置；返回 `{reachable, status, elapsed_ms, error, detail, local_target, loopback_ok, suggested_target, needs_https, https_target}`；`error` 是稳定类别（`dns_timeout`、`dns_failure`、`connect_failed`、`loopback`、`port` 等），`detail` 是截断到 160 字节、去掉换行的底层错误，只用于排障，不含口令与请求头。测试超时 10s，掩码直连模式跳过目标拦截。反代模式下若目标是 NAS 本机 LAN IP，首次拨号失败后会再拨 `127.0.0.1` / `[::1]`；回环可达时返回 `local_target=true`、`loopback_ok=true` 与 `suggested_target`（仅 HTTP，避免 HTTPS 证书域名不匹配），前端据此显示“改用回环地址”。反代模式下目标是 `http` 且 TCP 可达时，再发一次不跟随跳转的 HTTP `GET /`：返回 3xx 且 `Location` 指向同主机 `https://` 时，或 HTTP 无正常响应（含 400）而同端口 TLS 握手能成功（探测不校验证书）时，返回 `needs_https=true` 与 `https_target`（建议的 https origin），前端据此提示并给“改用 https://…”按钮；不自动改协议。
- `start` / `stop` 只接受已安装状态：start 调用 `appcenter-cli start` 并等到 `running`（最长 60s），stop 调用 `appcenter-cli stop`；结果写回 runtime state，CLI 错误原样映射为 502。
- `desktop` 只切换已存 spec 的 `no_display`：已安装应用会触发一次完整的重新打包/卸载/安装（异步，返回 `operation_id`），草稿只落盘；操作进行中返回 409。列表按钮据此显示“隐藏桌面 / 显示桌面”。
- `appnames/check` 规则：正则、保留名、state 冲突、`appcenter-cli list` 冲突。
- `icon-library` 只在用户点按时执行：body `{appname?, display_name?, dns_server?}`，候选按 display_name、appname、去掉全局前后缀的 appname 依次归一化成 slug（小写、非字母数字折叠成单个 `-`），逐个请求 `https://cdn.jsdelivr.net/gh/homarr-labs/dashboard-icons/png/<slug>.png`（可用 `Config.IconLibraryBase` 覆盖），全程 15s、单个图标 ≤2MB、走固定 DNS 与地址拦截（库地址本身是回环时放行）；命中返回 `{icon_data, slug}`，全不命中 404 `icon_library_not_found`，网络/解码失败 502 `icon_library_failed`。
- `icon-file` 只在用户点按时执行：body `{path}`；`path` 必须是 NAS 绝对路径（可带 `file://`），只读常规文件、≤20MiB、≤32M 像素，走 `icon.NormalizeLocal`（任意尺寸缩放到 256/64），返回 `{icon_data, path}`；相对路径或不可读文件返回 400。
- `nas-files` 供“从 NAS 读取”的浏览器使用：不带 `path` 返回存储空间根（`/volN`）；带 `path` 时只列出该目录下的文件夹与图片（png/jpg/jpeg/webp/bmp/gif/ico），跳过隐藏项和符号链接，单目录最多 2000 条；路径必须落在 `/volN` 内，越界返回 400 `outside_roots`。
- `favicon` 只在用户点按时执行：body `{target_url, dns_server?, skip_tls_verify?, allow_loopback?}`；走同一目标拦截与 DNS 设置，页面最多读 256KiB、单个图标最多 2MiB、总超时 10s、最多 5 跳重定向（可跨源，每跳都过目标拦截与固定 DNS）；先读 web app manifest 的 `icons[]`（最大者优先），再读 `<link rel=icon|apple-touch-icon>`（按声明尺寸从大到小），再试 `/apple-touch-icon.png` 与 `/apple-touch-icon-precomposed.png`，最后试 `/favicon.ico`；manifest 与页面各限 256KiB，manifest 里的 svg 图标跳过；错误文本会去掉 URL 的 query，不把站点 token 写进日志；成功 `{icon_data}`，无图标 404 `favicon_not_found`，网络/解析失败 502 `favicon_failed`。
- 图标接口只返回 state 里的 PNG 字节；`size=64` 取 64 档，缺省 256 档；`Cache-Control: no-store`，避免换图后浏览器继续用旧图。
- 创建/更新请求体上限 8MiB，容纳 2MiB 图片的 base64 与 JSON 开销。
- 下载包只允许 state 里记录的路径，防目录穿越。
- 日志接口按行读，最多 1000 行；脱敏 Authorization/Cookie/Set-Cookie/口令。

### 8.3 启动对账

1. 读 state；损坏则备份 `state.json.bad.<ts>` 并以空 state 启动（记日志，不自动删应用）。
2. 调 `appcenter-cli list`；失败只警告，列表标“状态未知”。
3. state 有、list 无：`missing`（若最近操作是 install 且未完成，则 `failed`）。
4. list 有、state 无：`unmanaged`，只读展示，可“纳管”或“卸载”。
5. `last_operation.status=running`：标 `interrupted`；按 list 的实际状态修正 runtime。
6. 不自动启动/卸载任何应用；只有用户操作才改。

## 9. 构建、安装与生命周期

### 9.1 生成器

- 纯 Go 实现 tar/gzip，不依赖 `fnpack`；生成后仍可用 `fnpack` 校验（可选）。已实现为 `internal/fpk.BuildProxy`，开发期用 `cmd/build-fpk` 调同一构建器；托管台后续直接复用，不另写打包逻辑。
- 流程：校验 spec → 建 `build/<uuid>/app/` → 写 config.json（0600）→ 复制图标/二进制 → 打 `app.tgz` → 算 md5 → 写 manifest → 写 cmd/config/wizard → 打外层 fpk（0600）→ 预检 → 移到 `packages/<appname>/<version>-<unix>.fpk`。
- 构建目录在 `$TRIM_PKGVAR/build/<uuid>/`，成功或失败后删除；不落 `/tmp`。
- 包保留当前 + 上一版；删除更旧；`last-known-good` 单独指针。
- 生成后做 §9.2 预检；预检失败不写 state 为 installing。

### 9.2 预检

必须逐项通过：

1. appname 正则/长度/保留名；与 state、list 无冲突。
2. display_name/desc/entry_title/version 长度与字符。
3. target 规范化；reverse 下目标拦截；direct 下无 basic_auth。
4. manifest 字段无换行/非法字符；`desktop_applaunchname == app/ui/config` 的唯一 key。
5. `app.tgz` 根下存在 `ui/config`、`ui/images/icon_64.png`、`ui/images/icon_256.png`、`bin/proxy`、`config.json`；无 `app/` 前缀；无符号链接/绝对路径/`..`。
6. `config/privilege`、`config/resource` 存在且 JSON 合法。
7. `cmd/` 九个文件存在且 0755。
8. `checksum` 等于 `md5(app.tgz)`。
9. 图标 64/256 PNG，RGBA，尺寸精确。
10. 包内 `config.json` 能被代理同一套解析器解析。
11. `service_port` 在 20000–29999；与 state 中其他 target 的端口不重复；生成前 bind 测试可用（分配时已 bind 过一次，预检再确认一次）；`ui/config.port` 与 manifest `service_port` 相等。

T2 的“端口 bind 预检”恢复：代理入口使用独立端口，分配与预检都要做。回收在删除 target 时完成；手工卸载的应用若仍留着 state，由对账标记 missing 并释放端口。

### 9.3 安装

1. 定位 CLI：`/usr/local/bin/appcenter-cli` → `/var/apps/appcenter/target/bin/appcenter-cli` → `/usr/bin/appcenter-cli` → `PATH`；必须 root（`os.Geteuid()==0`），否则 `cli_not_root`。
2. 已存在同名应用：
   - 属于本台且 `running`：按 upgrade/reinstall 先卸载；
   - `starting`：等待到 running 或 300s 超时；
   - `stopped`：可直接卸载；
   - 不属于本台：`appname_conflict`。
3. `appcenter-cli install-fpk -v <volume> <package>`，超时 60s；`cmd.Dir` 设为包目录；不传 `--force`/`--yes`。
4. 成功判定：exit 0 + stdout 含 `Installation complete`；否则解析 `[Error]...` 转可读错误；exit 0 但无标记也视为失败。
5. 安装后每 2s 调 `appcenter-cli list`，最多 300s：
   - running → 成功；
   - starting → 继续等；
   - stopped → `start <appname>` 一次，再等 60s；
   - 超时 → `installed_not_running`，保留包，允许重试/卸载。
6. `starting` 期间绝不执行 start/stop/uninstall；遇到 `10500` 视为“还没起来”，等待后重试一次。
7. 成功后更新 state：`running`、installed_version、package_path、sha256、last_known_good（首次或成功升级）。

### 9.4 卸载与删除

- `uninstall <appname>`，超时 60s；成功标记 `uninstall success`；然后 `list` 轮询最多 60s 确认消失。
- `starting` 时先等 running；`10500` 等 5s 重试一次；仍失败 → `uninstall_failed`。
- 删除目标两段式：先卸载；成功且 list 消失才删 state；失败保留记录与包，状态 `uninstall_failed`。
- 删除成功后 best-effort 删包目录与日志；不删用户其他数据。

### 9.5 升级与回滚

- 升级 = 生成新包 → 预检 → 等当前 running → 卸载 → 安装新包 → 轮询。
- 安装失败：用 `last-known-good` 包回滚（同样卸载→安装→轮询）；回滚成功 → `failed` + 旧版本运行；回滚失败 → `broken`。
- 新包成功后才把 `last-known-good` 指向新包；旧包保留一版。
- 版本号默认 1.0.0，用户可改；不自动 bump；相同版本允许重装（reinstall）。

### 9.6 锁与并发

- 每 target 一把进程内互斥锁；所有 CLI 变更操作共享一个全局信号量（容量 1）。
- 操作开始写 `last_operation {id, kind, status:running, started_at}`；结束写 succeeded/failed。
- 启动时若发现 running 且超过 10 分钟，标 interrupted 并按 list 对账；不超过 10 分钟也标 interrupted（进程已重启，不可能还在跑），但保留 started_at 供诊断。
- 读操作（list/status/log）不拿全局锁，可并行。

## 10. 界面

### 10.1 四步向导

1. **目标**：target_url 输入；target-test 按钮（非阻断）；格式错误才禁用下一步；反代模式显示“目标拦截”提示。目标地址下方有 `localhost` / `127.0.0.1` 快捷填入（保留当前协议与端口）和“允许本机目标”开关（仅反代模式生效，仍拒绝管理端口）；输入 `localhost` / `*.localhost` / `127.0.0.1` / `::1` 时自动勾选。目标是 NAS 自己的 LAN IP 时，输入即提示 hairpin 风险。保存或导入时，反代模式下若目标是本机 LAN IP 且回环端口可达，自动改用 `127.0.0.1` / `[::1]` 并打开允许本机目标；`localhost` / `*.localhost` 保留原样、按回环处理；回环目标未勾选允许本机目标时校验失败。
2. **应用信息**：display_name、appname（编辑时锁定在应用信息页；目标地址在第 1 步可直接改。预填 `全局前缀 + slug + 全局后缀 + "." + 4hex`，默认前缀 `proxy.`；可改，异步 check）、description、图标（上传 PNG/JPEG/WebP/BMP/GIF/ICO，任意尺寸按长边缩放到 256×256，非正方形居中透明留边，≤2MB，大图由浏览器先压缩；或“从 NAS 读取”浏览 `/volN` 存储空间并选择图片；或“从站点获取”抓取目标图标，ICO 也接受、16×16 起；或“从图标库获取”按名称查 dashboard-icons；预览按完整图片显示；可恢复默认；编辑时显示当前自定义图标）、version（高级折叠，默认 1.0.0）。新建与编辑用同一个向导，但入口分开：新建从空白开始并停在第 1 步；编辑回填已有 target 后也停在第 1 步（目标可二次编辑），appname 在应用信息页锁定，第 1 步给出“保存后会重新生成并重装，appname 与入口端口不变”的提示；左侧步骤栏可回到已走过的步骤，向前仍逐步骤校验。不再有“新建/编辑”页签。
3. **入口与高级**：mode（reverse/direct）、lan_direct（默认勾选；仅 reverse；局域网访问时 302 到目标原始 IP/端口，外网仍走反向代理；loopback 目标用当前访问 Host + 原端口，NAS 换 IP 不需重建）、ui_type（url/iframe）、all_users（默认 false）、no_display、entry_title、install_volume、skip_tls_verify（仅 https+reverse）、allow_loopback（仅 reverse）、dns_server（仅 reverse；新建时预填全局设置，留空用系统解析器）、Basic Auth（开关 + 用户名/密码，仅 reverse）；端口只读展示（新建时“生成时自动分配”，编辑时显示已分配端口）。
4. **确认与生成**：摘要含图标来源（自定义上传/从站点抓取/默认）、DNS 服务器（系统默认或指定 IP）、入口端口与最终 URL；生成按钮；进度 5 步（校验 → 生成包 → 安装 → 启动 → 完成）；失败停在对应步骤，提供下载 fpk、查看日志、重试；成功后 toast 提示并自动回到列表。

### 10.2 列表

列：应用（display_name + appname）、目标、模式、入口（局域网/自定义域名下为 `http://<host>:<port>/`；FN Connect 访问时为应用子域 `https://<appname 点→连字符>-main.<当前域名>/`，见 `docs/research/fnos-fnconnect-entry-url.md`）、状态、最近操作（时间 + 结果 + 短原因）、操作（打开/编辑/重装/回滚/删除/下载/日志）。

- 编辑：appname 锁定；保存后若已安装，提示“将重新生成并重装”；可“另存为新应用”（新 appname）。
- 删除：二次确认，输入 appname 才可提交；卸载失败展示原因与重试。
- 删除、回滚提交后轮询操作到终态，再自动刷新列表；不要求用户切换视图。
- 安装成功自动回列表；列表入口可直接点击打开。
- 入口 URL 规则（前端按 `location.hostname` 判定）：
  - 当前域名后缀属于 `fnos.net` / `5ddd.com` / `trzznas.com`（FN Connect 公网访问）时，入口为 `https://<fnDomain>.<当前域名>/`，其中 `fnDomain` = 入口键（`desktop_applaunchname`）小写、点换成连字符，默认入口名 `Application` 省略；本项目入口键固定 `<appname>.main`，故为 `<appname 点→连字符>-main`。此时不再提示端口不可达，改为提示“需在 FN Connect 里发布该应用”。
  - 其余情况（局域网 IP、自定义域名）仍为 `http://<host>:<port>/`，`/api/network` 判定为外网时显示“外网访问，端口通常不可达”，点击入口先弹提示（复制地址 / 仍然尝试）。
- FN Connect 子域规则属于从官方前端行为与实例归纳的推断，命中不到时退化为端口 URL，不能让入口无法显示。
- 批量导入入口在列表页工具栏「批量导入」：弹窗内选择 JSON 文件或直接粘贴 → 「预览」展示“将新建 N 个 / 接管并重装 M 个 / 跳过 K 个”、逐行端口与原因（含图标来源与图标错误）→ 勾选「同时还原全局设置」时按文件的 settings 块覆盖前后缀与默认 DNS → 「开始导入」显示每行状态（排队/检测目标/安装中/完成/失败/未安装）并轮询到结束，结束后自动刷新列表与设置。
- 备份/还原按这两条路走：换机或重装托管台前点「导出全部」得到一份带图标与 settings 的 JSON；新环境里导入这份文件，已装同名应用被接管重装、未装的按备份端口新建。单条「导出」只用于迁移一个目标，不带 settings。
- 导出入口两个：工具栏「导出全部」下载包含全部目标的单个 JSON；每行的「导出」下载只含该目标的单个 JSON。两者都默认内嵌图标。
- 两个页签：「已托管的代理应用」与「系统里已有、但不在托管台的应用」。后者只读，页签上带数量角标；切到它时不影响选择状态。
- 图标：已托管的应用有自定义图标时用 `/api/targets/{id}/icon`，否则用内置默认图标；未纳管的应用用 `/api/apps/{appname}/icon` 读它在安装目录里的真实图标，读不到就退回默认图标（前端 `onerror` 兜底）。
- 多选：每行一个复选框 + 表头全选（跳过正在处理的行）。选中后出现选择条，提供「下载所选」（`/api/packages?ids=`）、「导出所选」（`/api/export?ids=`）、「删除所选」、「取消选择」；单条删除也走同一套批量流程。
- 删除即时反馈：点删除立刻把该行标成 busy（状态列转圈 +「正在卸载」，操作列收起），再以 700ms 间隔轮询操作；完成后刷新列表。批量删除逐条串行执行，单条失败记原因并继续，最后一次性 toast 汇总。
- 小屏适配：≤860px 面板头竖排、工具栏换行、页签横向滚动；≤760px 表格转为卡片（隐藏表头，用 `data-label` 在每格左侧显示列名，复选框绝对定位到卡片右上角），操作按钮左对齐换行，不出现横向滚动。
- 不做实时健康检查；提供刷新。
- 空状态给“新建代理应用”按钮。
- 所有错误用统一 toast + 字段级错误；不显示上游/堆栈。

## 11. 测试与验收

### 11.1 单元测试

- target 规范化表（IPv4/域名/IPv6/默认端口/path 拒绝/userinfo 拒绝）。
- dns_server 校验（空/IPv4/IPv6 通过；host:port、主机名、非法 IP 拒绝）；settings 默认值进入新建 target 与包内 config.json。
- appname/version/display/desc 校验。
- 目标拦截 CIDR 表（含 IPv4-mapped、混合解析、allow_loopback、端口拒绝）。
- Cookie Path 根路径分支（空/`/`/绝对路径/非法相对）；Location 同 origin/跨 origin/相对。
- 端口分配：区间、跳过已用、bind 失败跳过、耗尽报错；`Port=0` 只在测试/构建层允许。
- hop-by-hop 头、Forwarded 清理、Origin/Referer 改写。
- config/state JSON 解析、缺省、未知键、原子写。
- manifest 生成与 checksum；app.tgz 成员/权限/无符号链接。
- 状态机迁移表。

### 11.2 黄金包测试

对固定 spec 生成 fpk，断言：

- 成员集合与顺序无关；
- manifest 含 appname/version/display_name/desc/platform/source/maintainer/distributor/os_min_version/desktop_uidir/desktop_applaunchname/service_port/checkport/checksum；
- 不含 install_type/arch；
- `app.tgz` 根下直接 `ui/`、`bin/`、`config.json`；
- `ui/config` key == desktop_applaunchname，`port` == service_port，`url` == `/`；
- checksum == md5(app.tgz)；
- 权限/大小/图标尺寸；
- `config/privilege` 与 fnOS 模板逐字节一致；
- config.json 不含明文口令。

### 11.3 集成测试

- 假 CLI（shell 脚本）模拟：成功、exit 0 无标记、10111、10500、starting 超时、stopped→start、卸载失败；验证轮询、错误映射、回滚、锁。
- 假 target HTTP server（代理以 TCP 端口启动）：reverse 正常、重定向、Set-Cookie、SSE、大文件、WebSocket 升级、TLS 自签（skip_verify 开关）、502。
- 托管台 CGI handler：路径截断、Upgrade 501、socket 缺失 503。
- API：CSRF 缺失/错误、Origin 不符、appname 冲突、删除两段式、日志脱敏。

### 11.4 真机验收

1. 构建并安装 `daili.manager.fpk`（`sudo appcenter-cli install-fpk -v 1 ...`），确认 running。
2. 打开 `/cgi/ThirdParty/daili.manager/index.cgi/`，四步创建一个反代目标。
3. `sudo appcenter-cli list` 看到代理 running；浏览器打开 `http://<fnos-host>:<port>/`，目标首页与**绝对路径资源**（如 `/static/app.js`）都正常。
4. 直连应用：入口 302 到目标，后续浏览器地址是目标。
5. Basic Auth：401 → 正确口令 200；错误口令不泄露。
6. 目标为 `127.0.0.1` 时默认 502；开 allow_loopback 后可访问（若目标确实在本机）。
7. 修改 display_name 后重新应用；升级失败注入（坏包）后回滚到上一版。
8. 删除应用：先卸载，list 消失，state 清空；卸载失败保留 uninstall_failed。
9. 重启托管台后 state 对账：missing/unmanaged 正确。
10. 日志不含口令/Cookie/query；错误页不含上游。

**截至 2026-11-18 的真机结果**（同一台 fnOS 上跑的是托管台 `daili.manager` 与它生成的代理包）：

- 已通过：步骤 1、2、8；另外走通了“导出全部 → 卸载并重装托管台 → 导入还原”整圈——已装同名应用被接管重装，端口按备份沿用，图标与认证哈希保持。
- 已通过：列表的两个页签、两处应用图标、删除即时反馈、批量删除（每删完一条立刻刷新）、小屏卡片布局。
- 尚未验收：步骤 3 的真实站点整站（静态资源落在绝对路径的站点）、步骤 4（直连 302）、步骤 5（Basic Auth）、步骤 9（重启对账）、步骤 10（日志脱敏抽查）。

## 12. 实现切分（建议顺序）

1. **基础库**：target 规范化、校验、状态/配置 JSON、原子写、日志脱敏。
2. **fpk 生成器**：tar/gzip、manifest、checksum、图标、预检；黄金包测试。
3. **代理二进制**：serve/cgi、reverse/direct、guard、auth、headers、错误页。
4. **CLI 客户端**：定位、执行、输出解析、list/status 轮询、错误映射。
5. **托管台服务**：state、API、CSRF、构建/安装/卸载/升级/回滚、锁、对账。
6. **UI**：四步向导、列表、操作与轮询、错误展示。
7. **真机验收**：按 §11.4。

## 13. 已知限制

1. 托管台管理员认证只依赖飞牛登录态 + `allUsers=false`；知道 URL 的普通登录用户可能访问。需要更强隔离时另开票。
2. 托管台 CGI 入口不支持 WebSocket（Upgrade 返回 501）；代理应用走独立 TCP 端口，WebSocket（实测握手 101）与 SSE（首字节即时）可用。
3. 代理端口需要从局域网可达；飞牛防火墙若启用需放行 20000–29999，规则未实测。端口被其他进程占用时安装后启动失败，需换端口重建（删除后新建）。
4. iframe 模式受目标 `X-Frame-Options`/`CSP frame-ancestors` 限制；默认 `url` 新标签可绕开。
5. Basic Auth 在 HTTP 入口上明文传输；不负责加密；需要加密时用 HTTPS 入口或直连。
6. 不做 HTML/绝对 URL 改写；独立端口让目标页的绝对路径（`/static/app.js`）自然落到代理 origin，因此不依赖站点使用相对路径。**页面内指向目标自身 origin 的绝对 URL（`https://github.com/...`）不改写**：点击后浏览器直接去目标站，登录态与代理 origin 分裂成两份（实测 github 首页 94 处、grafana 62 处、cloudflare 22 处；HA/qBittorrent 这类相对路径为主的 app 不受影响）。
7. 应用中心不校验 checksum/desktop_applaunchname 一致性（V1 实测）；正确性由生成器预检保证。
8. `install-fpk` 不支持原地升级；升级必然卸载重装，期间入口短暂不可用。
9. 非 root 无法调 CLI；托管台必须 run-as root。
10. 每个应用一个入口；多入口/多目标 v1 不做。
11. ARM 包需在 ARM 构建；v1 先发 x86。
12. 目标 DNS 在创建时失败仍允许保存；运行时每次拨号重新解析并拦截。
13. 自指绝对 URL 的取舍见第 6 条；`docs/research/compat-matrix.md` 记录各站点的实测计数。
14. 目标返回跨 origin 的 3xx（如 gitlab.com → about.gitlab.com）时不改 `Location`，浏览器直接离开入口；同 scheme+host 的绝对 `Location` 改写成路径；同主机但 http↔https 协议不同的跳转不透传，改为 502 提示页并给出应改用的目标地址（否则会把目标地址——例如 `https://127.0.0.1:…`——交给浏览器，使其绕过代理）。
15. 站点大量使用 CDN/多子域资源时（github 的 `github.githubassets.com`），资源由浏览器直连 CDN，不走代理；这不影响页面渲染，但代理看不到这部分流量。

## 14. 决议映射

| 决议 | 来源 | 本规格位置 |
|---|---|---|
| 每包内嵌通用二进制 + config.json | T1 #7 | §3.2、§5.3 |
| 独立端口 + 新标签 | T1 #7；2026-11-16 恢复（CGI 前缀破坏绝对路径） | §3.2、§3.3、§5.4 |
| 端口 20000–29999 | T1 #7（2026-11-16 恢复：分配 + 拦截） | §4.3、§7.5、§9.2 |
| 目标只收 origin | T1 #7 | §4.2 |
| 直连 302 | T1 #7 | §7.4 |
| run-as package / manager root | T1 #7、T2 #4 | §3、§5.2、§5.3 |
| 一应用一入口 | T1 #7 | §2、§5.4 |
| install-fpk、轮询、回滚、锁 | T2 #4、V1 #10 | §9 |
| state.json、对账、missing/unmanaged | T2 #4 | §4.4、§8.3 |
| 包保留当前+上一版 | T2 #4 | §9.1 |
| 默认卷 + 改卷重装 | T2 #4 | §9.3 |
| 托管台 CGI、allUsers=false、CSRF | T3 #9（网关部分作废） | §8.1 |
| 代理默认 allUsers=false | T3 #9 | §5.4 |
| Basic Auth | T3 #9 | §7.6 |
| 目标拦截 | T3 #9 | §7.5 |
| 错误页/日志脱敏 | T3 #9 | §7.7 |
| 四步向导、字段分层、列表 | T4 #6 | §10 |
| 内置图标 | T4 #6 | §5.4 |
| TLS 校验/开关 | T5 #3 | §7.2 |
| Host/SNI=target、X-Forwarded-* | T5 #3 | §7.2 |
| Location/Cookie/安全头 | T5 #3（Cookie Path 按入口根路径修正） | §7.2、§7.3 |
| WS/SSE、超时、流式 | T5 #3（代理端口恢复支持；托管台 CGI 501） | §6、§7.2、§13 |
| 代理入口恢复独立 TCP 端口 | 2026-11-16 用户决策 | §3.2、§3.3、§7.3、§11.4 |
| CGI 入口 | 2026-11-16 源码复核；仅托管台 | §3、§5、§6 |

## 15. 未在真机验证的风险
- 已确认（2026-11-18 真机）：`run-as root` + manifest 不写 `install_type` 的组合能正常安装、启动并长期运行，不需要回退写 `install_type=root`；V1 只验证过 package + 空 `install_type` 的顾虑可以撤销。
- 真实站点的整站反代、直连 302、Basic Auth 仍只在本地假 target 上测过，未拿真实站点验收（见 §11.4 末尾的真机结果）。
