# tdl GUI — 前后端契约（v1，冻结）

> 本文件是**唯一契约**。后端实现 `tdl/gui/*.go`，前端实现 `tdl/gui/web/*`，两侧都按本文件写，
> 任何一方想改契约必须先改本文件并在提交说明里写出来。

## 变更记录

### 2026-11-06 后端实现时的对齐（均为向后兼容的补充，前端已实现的行为不变）

1. `GET /api/state` 追加可选字段 `error`：连接 Telegram 失败时给中文原因，正常时为 `null`/缺省。
2. `GET /api/tasks` 明确返回 `{"tasks":[...]}`。
3. `POST /api/tasks/{id}/remove` 对 `running`/`queued` 的任务返回 400 `{"error":"任务还在进行中，请先取消"}`。
4. `POST /api/chats/export` 的 `input` 宽松解析：接受数字、数字数组或逗号分隔字符串；`type` 缺省按 `time` 处理，`last` 默认取最近 100 条。
5. `PUT /api/config` 只把本次提交的键合并写回 `gui.json`（默认值不落盘），未知字段原样保留；返回合并后的完整 Config。
6. `template` 保存前会用样例数据渲染一次，字段名写错（如 `{{ .Bad }}`）直接 400，避免下载到一半才失败。
7. `POST /api/open`：`mode=url` 只接受 `http/https`。
8. `tdl gui --open`：`--server`/`--browser` 模式下启动后自动打开浏览器；窗口模式忽略（窗口本身就是界面）。
9. 登录事件：TCP 预检阶段就失败时只会推一条 `stage=error`，不会有 `connecting`；`stage=qr` 的 `qrPng` 为 512×512 PNG 的 dataURL。
10. `GET /api/fs` 空 `path` 时只回 `drives`（Linux 下额外带 `/vol1`、`/vol2`、`/vol3`、`/mnt`、`/media`、`/home` 中存在的目录）；`files=1` 才返回文件列表，最多 5000 项。
11. 新增三条「界面用的图」接口 `GET /api/avatar`、`GET /api/thumb`、`GET /api/raw`（见 2.11）。它们只被前端 `<img>`/`<video>` 当 `src` 用，不改变任何既有接口的字段。

### 2026-11-07 会话文件选择（进群聊挑文件下载）
- 新增 `GET /api/messages`（2.4.1）：按页读会话历史，标出可下载的媒体消息。
- `POST /api/download` 新增 `chats` 字段（见 2.6）：直接按「会话 + 消息 ID」建下载任务，
  下载器内部走 `dl.Options.Dialogs`，不再需要 t.me 链接。
- 前端：会话详情新增「会话文件」区，弹窗支持多选、全选、清空、加载更早消息。

### 2026-12-09 0.22.0-win：修缺陷、加退出入口、便携化（本文件逐条对齐实现）

这一版把契约里**写错的和没写的**都改对了。下面是行为变化，前端与后端已同步：

**新增**
1. `POST /api/quit`（2.12）：windowsgui 构建没有控制台、也没有托盘，这是唯一的正常退出入口。
2. `GET /api/msgthumb`（2.11）：补进契约——之前只在代码里，文档漏了。
3. `/api/state` 新增 `degraded`、`dataDirError`、`portable`（2.2）；`browserMode`/`browserReason` 也写进示例。
4. `Task.files[].path`：每个文件在磁盘上的完整路径（2.6）。前端不再自己拼路径。

**行为变化**
5. `POST /api/tasks/{id}/cancel|remove` 失败时返回 **409**，不是 400（原来文档写 400，实现一直是 400；
   现在统一改成 409 Conflict，因为它是「状态冲突」不是「请求格式错误」）。
6. `GET /api/messages` 的 `limit` 上限 **200 → 100**。前端一直用 100，行为不变；
   上限压低是因为 200 会更容易撞上 FLOOD_WAIT。
7. `/api/avatar`、`/api/msgthumb`：**只有「确实不存在」才 404**，传输/网络类失败一律 **502 且不写负缓存**。
   前端据此区分「退回类型图标」和「重试」。之前所有错误都当 404，一次网络抖动会让整屏头像黑 5 分钟。
8. `POST /api/open` 的 `mode=dir|file` 增加路径白名单（2.10）：只允许下载目录、数据目录、已有任务的目录。
   不在范围内返回 **403**。`mode=url` 不变。`GET /api/fs`（选目录）**不受限制**，仍可浏览任意盘符。
9. `Task.itemsDone` 在 `status=done` 时**不再等于** `itemsTotal`：下载器会跳过不可下载的消息
   （被清理的媒体、无尺寸的照片等），跳过的不能算完成。前端按 `done/total` 显示「完成 N/M」。
10. `Task.files[].speed` **删除**（任务级 `speed` 保留）。它声明了但从来没写过值，前端也没用。
11. `Config.closeToTray` **删除**：整个 Go 树里没有任何托盘实现，它是个空开关，
    前端却拿它决定「关窗前要不要确认」。老 `gui.json` 里的该键会被原样保留，不需要迁移。

**文档修正（实现没变，是文档写错了）**
12. `GET /api/tasks` 返回顺序是**旧→新**（`order` 追加序），倒序由前端做；原来写「按创建时间倒序」。
13. `kind` 里删掉 `other`：`convertMessage` 的 default 分支不产出它，只有 `text|photo|video|audio|document`。
14. `files=1` 标注为「前端已不再使用」（保留兼容，避免老脚本报错）。
15. §2.5/§2.6 的交叉引用修正（下载请求体在 2.5，任务对象在 2.6）。
16. `closeToTray` 相关的 §5 措辞删除：窗口关闭就是退出进程，无条件。

## 0. 运行时形态

- 单个 Windows 可执行文件 `tdl-gui.exe`（GUI 子系统，无控制台）。
- 进程内起一个 **只监听回环** 的 HTTP 服务：`http://127.0.0.1:<随机端口>/`。
- 窗口（WebView2）加载 `http://127.0.0.1:<port>/?k=<token>`；服务端校验 token 后 `Set-Cookie: tdlgui=<token>; Path=/; SameSite=Strict`，
  然后 302 到 `/`。没有 cookie 且没有 `?k=` 的 `/api/*` 一律 `401 {"error":"unauthorized"}`。
- `--server` 模式：不起窗口，只跑服务（自动化测试与 wine 冒烟用），启动后把实际端口写到
  `<datadir>/gui-port.txt`，并打印到 stdout。
- 静态资源走 `go:embed`，`/` → `web/index.html`，`/app.js`、`/style.css`、`/i18n.json`、`/icon.png` 同理。
  `Cache-Control: no-store`（避免升级后旧缓存）。

## 1. 通用约定

- 除 `/api/health` 外所有接口都要过 token 校验。
- 出错：HTTP 4xx/5xx + `{"error":"人话错误信息"}`（中文优先，前端直接展示）。
- 请求/响应都 `Content-Type: application/json; charset=utf-8`（PUT/POST body 为 JSON）。
- 字段名统一 `camelCase`。
- 所有时间字符串用 RFC3339 本地时间；时长单位秒（`etaSec`），大小单位字节（int64）。
- SSE 事件名固定（见 §4），前端只依赖事件名 + 字段，不依赖顺序。

## 2. REST

### 2.1 `GET /api/health`
免鉴权。`{"ok":true,"version":"0.22.0-win","port":12345}`

### 2.2 `GET /api/state`
```json
{
  "version": "0.22.0-win",
  "loggedIn": true,
  "connecting": false,
  "degraded": false,
  "user": {"id": 123456, "username": "alice", "firstName": "Alice", "phone": "+86..."},
  "platform": "windows",
  "dataDir": "C:\\Users\\me\\.tdl",
  "portable": false,
  "browserMode": false,
  "browserReason": "",
  "config": { ... §2.9 Config ... }
}
```
未登录时 `loggedIn=false, user=null`。

补充字段（全部 `omitempty`，老前端忽略也不受影响）：

| 字段 | 含义 |
| --- | --- |
| `error` | 当前连接失败的中文原因；正常时缺省 |
| `degraded` | 本地会话还在、只是连接暂时断了（正在重连）。界面应显示「连接中断，正在重连」，**不要**把人踢回登录页 |
| `dataDirError` | 数据目录是降级出来的（HOME 读不到、目标只读等）。界面顶部要直接告诉用户「数据没落在你期望的位置」 |
| `portable` | 绿色版模式：数据目录由 `TDL_DATA_DIR` 或 exe 旁边的 `portable.txt` 指定，不往 `%LOCALAPPDATA%` 写任何东西 |
| `browserMode` / `browserReason` | 这次没开出独立窗口（跑在浏览器里）及原因：没有 WebView2 运行时 / 初始化超时 |

`degraded` 与 `loggedIn` 是两件事：`degraded=true` 时 `loggedIn` 仍为 `true`，
只有 Telegram 明确判定本地会话失效（`errUnauthorized`）才会把 `loggedIn` 置 false。

### 2.3 登录

**二维码**（主推）
- `POST /api/login/qr` → `{"started":true}`；立刻返回，过程全走 SSE `login` 事件。
- `POST /api/login/qr/password` body `{"password":"..."}` → `{"ok":true}`，仅在需要 2FA 时调用。

**手机号 + 验证码**
- `POST /api/login/code` body `{"phone":"+8613800000000"}` → `{"sent":true}`，随后 SSE `login` 事件 `stage="code_sent"`。
- `POST /api/login/code/verify` body `{"code":"12345","password":"可选2FA"}` → `{"ok":true}`，之后 SSE `stage="done"`。

**桌面授权（可选，v1 可不做前端入口）**
- `POST /api/login/desktop` body `{"session":"<base64 或路径>"}`。

- `POST /api/login/logout` → `{"ok":true}`，删除当前 namespace 的 session 并断开连接，SSE 推 `state`。

### 2.4 `GET /api/chats?query=&limit=500`
```json
{"chats":[{"id":-100123,"type":"channel","title":"xxx","username":"xxx","topics":[{"id":2,"title":"General"}]}],
 "cached":true,"updatedAt":"2026-11-06T20:00:00+08:00"}
```
`type` ∈ `private|group|channel|unknown`。列表缓存 120s（`?refresh=1` 强制刷新）。首次拉取可能 10s+，前端要转圈。

### 2.4.1 `GET /api/messages?chat=&limit=50&offset=&files=1`
进群聊/频道挑文件用的会话消息浏览（只读）。
```json
{"messages":[{"id":12345,"date":1762400000,"kind":"video","text":"","file":"a.mp4","size":1234567,"hasFile":true}],
 "next":12345,"hasMore":true}
```
- `kind` ∈ `text|photo|video|audio|document`；`hasFile=true` 的条目才可下载。
- 按新→旧返回，`limit` 缺省 50、上限 **100**。`offset` 传上一页的 `next`（最旧一条的 ID）继续往前翻，
  `hasMore=false` 表示到底了。
- `files=1` 只返回带文件的消息（**前端已不再使用**，保留兼容；翻页时 `hasMore` 以「这一页拿到多少消息」判断，可能一页里文件不多）。
- 未登录 401；会话解析失败 400；Telegram 报错 502。

**`hasFile` 的判据**：与下载器完全一致——都走 `tmedia.ExtractMedia`。它返回 false 的消息
（被清理的媒体、`Sizes` 为空的照片、`PhotoEmpty` 等）一律 `hasFile=false`，**不会**编一个
`photo_<id>.jpg` 之类的假文件名。下载器遇到这类消息只打一条 warning 跳过，
所以「界面说能下」必须等于「下载器真的会下」。

**补充字段**（全部 `omitempty`，聊天界面用，老前端忽略不受影响）：

| 字段 | 含义 |
| --- | --- |
| `out` | 自己发的（界面靠右、气泡换色） |
| `senderId` / `senderName` / `senderAvatar` | 发送者三件套，**只在群（普通群/超级群）里给**；`senderAvatar` 是可直接填 `<img src>` 的相对 URL |
| `groupedId` | >0 表示与相邻消息同属一个相册，界面合成九宫格 |
| `width` / `height` | 媒体原始像素，界面先占位，图加载完不跳 |
| `duration` | 视频/音频秒数 |
| `mime` | 原始 MIME |
| `thumb` | true 表示 `/api/msgthumb` 能给这条消息出缩略图 |

### 2.5 导出聊天（为下载做准备）
- `POST /api/chats/export`
```json
{"chat":"-100123","type":"last","input":[100],"output":"","filter":"true","withContent":false,"topic":0}
```
`type` ∈ `last|time|id`；`input` 含义同 CLI（last=数量；time/id=[起,止]）。`output` 为空时自动写到
`<dataDir>/export/<chat>_<时间戳>.json`。
- 长任务：先返回 `{"taskId":"..."}`，进度/结果走 SSE `task` 事件（`kind:"export"`，`files[0].path` 是产物路径）。

- `POST /api/download` 的请求体也可以只给「会话里勾选的消息」，不拼链接：
```json
{"dir":"D:/dl","chats":[{"chat":"-100123","ids":[12345,12346]}]}
```
`chat` 可以是 ID / `@username` / 链接，`ids` 是消息 ID（自动去重、丢弃非法值）。
此时忽略 `urls`/`files`，`dir` 为空则用配置里的下载目录。任务标题为「下载 N 个文件」。

### 2.6 任务
- `GET /api/tasks` → `{"tasks":[Task...]}`（**旧→新**，即创建顺序；倒序由前端做。最多保留 200 条）
- `POST /api/tasks/{id}/cancel` → `{"ok":true}`；失败 **409**（任务不存在 / 已结束）
- `POST /api/tasks/{id}/remove` → `{"ok":true}`；运行中返回 **409**「任务还在进行中，请先取消」

**Task 对象**（前后端唯一任务结构；`kind` ∈ `download|upload|export`）
```json
{
  "id": "t-175...-1",
  "kind": "download",
  "title": "3 个链接 · 12 个文件",
  "status": "running",              // queued|running|done|error|canceled
  "error": "",
  "dir": "D:\\Downloads",
  "createdAt": "2026-11-06T23:00:00+08:00",
  "finishedAt": "",
  "itemsTotal": 12, "itemsDone": 3,
  "totalBytes": 1073741824, "doneBytes": 268435456,
  "speed": 1048576, "etaSec": 700,
  "files": [
    {"name":"video.mp4","path":"D:\\\\Downloads\\\\video.mp4","status":"running","size":104857600,"done":52428800,"err":""}
  ]
}
```
`files` 最多回传最近 200 条 + 汇总；`status` 同 Task。

- `files[].path` 是该文件在磁盘上的**完整路径**：下载/上传是 `Dir + Name`，导出是输出文件。
  前端用它做预览和「打开文件」，不再自己拼路径。
- `files[].speed` **已删除**（速度只在任务级 `speed` 给）。
- `itemsDone` 在 `status=done` 时**可能小于** `itemsTotal`：下载器会跳过不可下载的消息
  （被清理的媒体、`Sizes` 为空的照片等），跳过的不能算完成。界面应按 `done/total`
  显示「完成 N/M」，不要假定成功即全部完成。
- `resumed`：true 表示这次任务是从上次未完成的位置续传的。

- `POST /api/download`
```json
{"urls":["https://t.me/c/123/456"], "files":[], "dir":"D:\\Downloads",
 "include":[], "exclude":[], "skipSame":false, "rewriteExt":false,
 "group":false, "desc":false, "takeout":false, "threads":4, "limit":2,
 "template":"{{ .DialogID }}_{{ .MessageID }}_{{ filenamify .FileName }}"}
```
`urls` 与 `files` 至少一个非空。返回 `{"taskId":"..."}`。
**续传语义**：默认 `continue=true`（发现上次未完成任务直接续传，不弹窗）；任务对象里带 `"resumed":true`。

- `POST /api/upload`
```json
{"chat":"-100123","thread":0,"paths":["C:\\a.mp4"],"caption":"","photo":false,"remove":false}
```
返回 `{"taskId":"..."}`。

### 2.7 诊断
- `POST /api/doctor` → `{"checks":[{"name":"DNS","ok":true,"detail":"telegram.org → 1.2.3.4","ms":35}],"ok":true}`

### 2.8 日志
- `GET /api/logs?limit=300` → `{"lines":[{"time":"...","level":"info","msg":"..."}]}`（内存环形缓冲 1000 条）

### 2.9 配置
- `GET /api/config` → Config
- `PUT /api/config` body = Config（可只传要改的字段）→ 返回完整 Config；写盘到 `<dataDir>/gui.json`
```json
{
  "downloadDir": "C:\\Users\\me\\Downloads\\tdl",
  "proxy": "",
  "threads": 4,
  "limit": 2,
  "poolSize": 8,
  "namespace": "default",
  "template": "{{ .DialogID }}_{{ .MessageID }}_{{ filenamify .FileName }}",
  "language": "zh-CN",
  "theme": "dark"
}
```
`closeToTray` **已删除**：整个 Go 树里没有任何托盘实现（`grep tray / Shell_NotifyIcon / systray`
只命中这个字段自己），它是个空开关，前端却拿它决定「关窗前要不要确认」。
老 `gui.json` 里的该键会被 store 原样保留（`map[string]json.RawMessage` 合并），不需要迁移。

### 2.10 文件系统（给“选择目录/文件”用，不做原生对话框）
- `GET /api/fs?path=D%3A%5C` → 
```json
{"path":"D:\\","parent":"","dirs":[{"name":"Downloads","path":"D:\\Downloads"}],
 "files":[{"name":"a.mp4","path":"D:\\a.mp4","size":123}],
 "drives":[{"name":"C:","path":"C:\\"}]}
```
`path` 为空 → 返回盘符列表（`drives` 有值、`dirs` 空）。`files` 仅在 `?files=1` 时返回。
隐藏/系统目录跳过（`$Recycle.Bin`、`System Volume Information` 等）。

- `POST /api/open` body `{"path":"D:\\Downloads","mode":"dir"}`，`mode` ∈ `dir|file|url` → 用系统默认程序打开。`{"ok":true}`
  - `mode=dir|file` **有路径白名单**：只允许下载目录、数据目录（`<dataDir>`）、或已有任务的目录之内。
    不在范围内返回 **403** `{"error":"这个路径不在本程序允许打开的范围内（下载目录、数据目录或已有任务的目录）"}`。
    这条是防「网页里的脚本诱导程序去打开任意本地路径」。
  - `mode=url` 只接受 `http`/`https`。
  - `GET /api/fs`（选目录用）**不受白名单限制**，仍可浏览任意盘符——用户选下载目录时需要能点进任何地方。

### 2.11 界面用的图（头像 / 缩略图 / 视频原始字节）

这三条不是给脚本读的数据接口，是给界面里的 `<img>`/`<video>` 直接填 `src` 的：

- `GET /api/avatar?chat=<id 或 @username>&big=1` → `image/jpeg`
  会话头像。`big=1` 取 640px 档，缺省 160px 档。**只有「确实没有头像」才 404**；
  未登录 401；传输/网络类失败一律 **502 且不写负缓存**。前端据此区分
  「退回类型图标」和「退避重试（600/1800/4500ms，仍失败才挂 `.ava-failed` 标记）」。
  结果按「会话+尺寸」缓存在 `<数据目录>/cache`，「没有头像」另有 5 分钟负缓存
  （上限 4096 条，最旧先淘汰，登录态变化时整体清空），避免列表重绘时反复请求 Telegram。
- `GET /api/msgthumb?id=<消息 ID>&chat=<会话>` → `image/jpeg`
  消息缩略图（相册九宫格、聊天里的图）。失败分类与 `/api/avatar` 完全相同：
  **只有确实没有缩略图才 404，传输类失败 502 且不缓存**。
- `GET /api/thumb?path=<绝对路径>&w=64` → `image/jpeg`
  本地图片缩略图，等比缩到宽 `w`（16–256，缺省 64，不放大）。不是图片返回 415。缓存键含文件大小与修改时间。
  **受 `mode=dir|file` 同一套路径白名单约束**（见 2.10）：不在范围内的路径 403。
- `GET /api/raw?path=<绝对路径>` → 原始字节，支持 `Range`（206 Partial Content）
  给 `<video preload="metadata">` 出首帧用；只放行图片/视频扩展名，文件上限 48MB。
  **同样受路径白名单约束**。

### 2.12 退出进程
- `POST /api/quit` → `{"ok":true}`（需要 token，和其它 `/api/*` 一样；`/api/health` 是唯一豁免）
- 实现细节：**先同步写回 200 并 Flush，再异步等 150ms 触发退出**。
  窗口一关进程随时可能结束，响应还没发出去前端就只看到连接断开，会误以为「退出失败」。
- 触发退出时同时关掉 listener（`srv.Shutdown`），不让一个正在关闭的实例继续接受新请求——
  否则第二次启动会以为它还活着，又把界面指向一个正在死的进程。
- 幂等：`RequestQuit` 用 `sync.Once`，并发调 8 次也只退一次。

## 3. 静态页

`GET /` 返回 `web/index.html`。前端是**纯静态**（无构建步骤、无 CDN、无外网依赖），
文件名固定：`index.html`、`style.css`、`app.js`、`i18n.json`、`icon.png`。

## 4. SSE `/api/events`

`Content-Type: text/event-stream`，`retry: 3000`。心跳每 15s 一行 `: ping`。

| event | data |
| --- | --- |
| `state` | 同 §2.2 `/api/state` 的完整对象 |
| `task` | 单个 Task 完整快照（同一 id 反复推，前端按 id 覆盖） |
| `login` | `{"stage":"connecting"\|"qr"\|"waiting"\|"need_2fa"\|"code_sent"\|"done"\|"error","qrPng":"data:image/png;base64,...","qrUrl":"tg://login?token=...","user":{...},"error":"..."}` |
| `log` | `{"time":"...","level":"info","msg":"..."}` |
| `toast` | `{"kind":"info\|success\|error","msg":"..."}` |

`stage` 语义：`qr` 每次二维码刷新都推（前端整图替换，不做局部重绘）；`waiting` 表示码已出、等扫码；
`need_2fa` 表示要密码，前端弹密码框；`done` 后紧跟一条 `state`。

## 5. 进程与生命周期

- 窗口关闭 → **退出进程**（无条件；没有托盘，也就没有「关闭到托盘」这回事）。
  任务运行中关闭前要二次确认（前端做）。`Config.closeToTray` 已删除。
- **退出入口 `POST /api/quit`**（2.12）：windowsgui 构建没有控制台，用户按不到 Ctrl+C，
  这是唯一的正常退出方式。返回 200 后进程才真正开始退出。
- 端口被占用 → 随机重试 10 次。
- 单实例：`<dataDir>/gui.lock` 文件锁，内容含 `pid` / `port` / `token` / `mode` / `hwnd`。
  **已有实例在窗口模式运行时，第二次启动会把那个窗口激活到前台并退出**（`IsWindow` +
  `GetWindowThreadProcessId` 校验句柄没被别的进程复用，再 `ShowWindow(SW_RESTORE)` +
  `SetForegroundWindow`）。只有当旧实例是浏览器模式、或锁文件是老格式（没有 `mode`/`hwnd`）时，
  才退化成「用默认浏览器打开它的 URL」。以前每次都会开一个新浏览器标签。

## 6. 目录与文件归属（避免并行开发互相踩）

| 路径 | 归属 |
| --- | --- |
| `tdl/gui/*.go`（除 `shell_*.go`、`icon_*.go`） | backend |
| `tdl/gui/web/**` | frontend |
| `tdl/gui/shell_*.go`、`tdl/gui/icon_*.go`、`tdl/assets/win/**`、`scripts/build-win.sh` | shell |
| `tdl/cmd/gui.go`、`tdl/main.go`、`tdl/main_gui.go` | backend |
| `tdl/app/dl/dl.go`、`tdl/app/up/up.go`、`tdl/app/login/{qr,code}.go`、`tdl/app/chat/ls.go` 的**新增补丁** | backend |
| `scripts/verify-win.sh`、`docs/windows-gui.md` | lead |

**Go 侧必须满足**：`CGO_ENABLED=0 GOOS=windows GOARCH=amd64` 能编译通过（不许引入 cgo 依赖）。
Linux 下 `CGO_ENABLED=0 go build ./...` 也要过（后端要能在 Linux 上跑起来做自动化测试）。
