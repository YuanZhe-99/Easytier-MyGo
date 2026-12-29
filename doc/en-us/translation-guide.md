# Translation guide

## 1. Scope

`doc/en-us/` is the primary English documentation tree and `doc/zh-cn/` is its complete Simplified Chinese mirror. User-interface strings live separately in the ARB localization catalogs (`locales/*.json`: English, Simplified Chinese, Traditional Chinese, and Japanese).

## 2. Structural parity

Every language directory under `doc/` must contain the exact same Markdown files, with the exact same heading count, heading level sequence, table row count, and byte-identical fenced code blocks. `go run ./tools/checkdocs` enforces this automatically in CI and local verification.

## 3. Never translated

Source code, CLI commands, file paths, TOML/JSON keys, Go package and function identifiers, version numbers, product names (`EasyTier`, `MyGo`, `Tailscale`, `Headscale`, `sing-tun`), and wire enum values (`local-fault`, `degraded`, `needs-fusion`, …) always stay in their original form.

## 4. Style

Write clear, natural sentences aimed at users and developers rather than word-for-word literal translations. Chinese prose uses standard full-width punctuation, inserting spaces around inline Latin words or numbers where it improves readability.

## 5. Glossary

| English | 简体中文 |
|---|---|
| user guide | 用户指南 |
| run mode | 运行方式 |
| No privileges | 免授权 |
| Follow GUI | 随界面 |
| Background service | 后台服务 |
| privileged helper | 特权助手 |
| operator | 操作者（operator） |
| core | 内核 |
| core manager | 内核管理 |
| network (profile) | 网络 |
| peer | 节点 |
| pane (content pane) | 内容面板（小窗） |
| corner radius (window / pane) | 圆角半径 |
| sidebar / rail | 侧边栏 / 图标栏 |
| top tabs / navigation layout | 顶部选项卡 / 导航布局 |
| insertion bar | 插入条 |
| Settings sheet | 设置面板 |
| notice card | 提示横幅（提示卡片） |
| virtual device | 虚拟网卡 |
| traffic lights (macOS) | 红绿灯按钮 |
| health | 健康状态 |
| bounded recovery | 有限恢复 |
| save / apply | 保存 / 应用 |
| tested / untested (EasyTier and mini) | 已测试 / 未测试（EasyTier 和 mini） |
| LocalAPI version / reference implementation | LocalAPI 版本 / 参考实现 |
| device name / alias | 设备名 / 别名 |
| instance ID | 实例 ID |
| Dock (macOS) | 程序坞 |
| MagicDNS name | MagicDNS 名称 |
| vendor logo | 厂商标志 |
| friendly name (of a peer) | 友好名称 |
| code signature | 代码签名 |
| designated requirement (macOS) | 指定要求 |
| notarization / notarized | 公证 / 经过公证 |
| quarantine (macOS) | 隔离属性 |
| first-run tour / Watch tour | 首次启动引导 / 重看引导 |
| sign in (to the computer) | 登录 |
| EasyTier mini / mini copy | EasyTier mini / mini 副本 |
| WireGuard portal | WireGuard 入口 |
| prefer existing relays | 优先使用已有中继 |
| certificate authority (CA) | 证书颁发机构（CA） |
| certificate job | 证书任务 |
| trust store | 信任库 |
| trust anchor | 信任锚点 |
| full chain | 完整证书链 |
| renewal window | 续期窗口 |
| issuer (of a certificate) | 签发者 |
| Certificate Transparency (CT) logs | 证书透明度（CT）日志 |
| hook | Hook |
| administrator approval | 管理员授权（批准） |
| peer credentials | 对端凭据 |
| exit node | 出口节点 |
| allow LAN access | 允许访问局域网 |
| proxy-only | 仅代理 |
| split default routes | 双半段默认路由 |
| bypass route | 绕行路由 |
| underlay | 底层链路 |
| route overlap | 路由重叠 |
| local network | 本地网络 |
| fail-open | 失效回退本地（fail-open） |
| MyGo DNS | MyGo DNS |
| legacy name (EasyTier MagicDNS) | 旧版名称（EasyTier MagicDNS） |
| Always-on VPN | 始终开启的 VPN |
| sparkline | 迷你折线图 |
| floating navigation bar / island | 浮动底栏 / 导航岛 |
| navigation rail | 侧边导航栏 |
| system tones | 系统色阶 |
| half-open hinge | 半开铰链 |
| predictive back | 预测式返回 |
| trusted Wi-Fi | 受信任的 Wi-Fi |
| network label (MyGo DNS) | 网络标签（MyGo DNS） |
| same name (conflict) | 重名（冲突） |
| forwarding rule | 转发规则 |
| Handle all DNS | 接管全部 DNS |
| routing domain | 路由域 |
| DNS rebinding | DNS 重绑定 |
| network map (netmap) | 网络映射（netmap） |
| sign-in URL | 登录链接（URL） |
| auth key | Auth Key（认证密钥） |
| device identity (`tailscaled.state`) | 设备身份（`tailscaled.state`） |
| userspace mode | 用户态模式 |
| TUN mode | TUN 模式 |
| unattended mode (`ForceDaemon`) | 无人值守模式（`ForceDaemon`） |
| pin (a core version) | 固定（内核版本） |
| tailnet | tailnet（Tailscale 网络） |
| sign out | 登出 |
| re-authenticate | 重新认证 |
| control server | 控制服务器 |
| split DNS | 分流 DNS |
| extra record (tailnet) | 额外记录 |
| search domain | 搜索域 |
| whole computer (Tailscale network with a TUN) | 整机模式 |
| peer relay (Tailscale) | 节点中继 |
| Direct / Relay / Offline / Idle (path chip) | 直连 / 中继 / 离线 / 空闲 |
| latency badge (Horizontal / Stacked) | 延迟徽标（横向 / 堆叠） |
| latency | 延迟 |
| packet loss | 丢包 |
| toast (passing message) | 提示消息 |
| device approval (tailnet) | 设备批准 |
| key expiry | 密钥过期 |
| offer as exit node | 作为出口节点提供 |
| update channel | 更新渠道 |
| unattended install (of a core update) | 无人值守安装（自动安装更新） |
| roll back (an update) | 回退 |
| Build here (compile on this computer) | 在本机构建 |
| MyGo build (of Tailscale for macOS) | MyGo 构建 |
| not built yet | 尚未构建 |
| machine name (admin console) | 机器名 |
| build tools | 构建工具 |
| source (where a core came from) | 来源 |
| same computer | 同一台电脑 |
| path (one address on one network) | 路径 |
| spread connections | 分摊连接 |
| computer ID | 电脑 ID |
| Quick Settings tile | 快捷设置磁贴 |
| VPN consent | VPN 授权 |
| lockdown (Always-on VPN) | 锁定模式（阻断非 VPN 连接） |
| Wi-Fi only | 仅限 Wi-Fi |
| apps outside the VPN | 不经过 VPN 的应用 |
| dispatcher (`netmux`) | 融合分发器（`netmux`） |
| Fusion mode | 融合模式 |
| Fusion adapter | 融合网卡 |
| Protocol stack | 协议栈 |
| Independent mode | 独立模式 |
| network priority | 网络优先级 |
| address conflict | 地址冲突 |
| MemTun | MemTun |
| foreground service | 前台服务 |
| on-demand standby | 按需待机 |
| Keep available for apps | 允许应用在后台被连 |
| scoped wake | 按网络唤醒 |
| in-flight request | 在途请求 |
| full snapshot | 完整快照 |
| capability watch | 能力监视 |
| traffic sample | 流量采样点 |
| power saving | 省电策略 |
| keep always awake | 始终保持唤醒 |
| background location | 后台定位 |
| menu bar / tray icon | 菜单栏 / 托盘图标 |
| template icon | 模板图标 |
| interface-scoped route (`-ifscope`) | 接口作用域路由（`-ifscope`） |
| System default DNS | 系统默认 DNS |
| query strategy (Ordered / Strict order / Parallel / Fastest) | 查询策略（顺序优先 / 严格顺序 / 并发 / 自动择优） |
| DNS-over-HTTPS (DoH) / DNS-over-TLS (DoT) | DNS-over-HTTPS（DoH）/ DNS-over-TLS（DoT） |
| bootstrap IP | 引导 IP |
| direct fallback | 直连兜底 |
| forwarding loop (DNS) | 转发环路（DNS） |
| VPN status notification (Android) | VPN 状态通知 |
| Quick panel (desktop tray flyout) | 快捷面板（桌面托盘浮层） |
| flyout | 浮窗 |
| inline script (certificate renewal hook) | 内联脚本（证书续期 Hook） |
| script snapshot (admin-locked hook copy) | 脚本快照（管理员独占 Hook 副本） |
| Node ID | 节点 ID（本机节点 ID） |
| App Network Assistant (App Assistant) | App 组网助手 |
| sibling app | 同系列应用（兄弟应用） |
| sharing mode | 共享通道 |
| no-system-VPN coexistence mode | 无系统 VPN 协同模式 |
| keep awake (wake lease) | 保持唤醒（唤醒保活租约） |
| Recognized MyGo devices | 已识别的 MyGo 设备 |
| MyGo services | MyGo 服务 |
| annotated tag | 附注标签 |
| Function Explanation Layer | 函数说明层 |

## 6. Review checklist

- `go run ./tools/checkdocs` passes (identical file list, heading counts, heading levels, table row counts, and fenced code blocks).
- Glossary terms are applied consistently and read naturally in Chinese.
- Internal document and section links point to the corresponding files and headings inside `doc/zh-cn/`.
