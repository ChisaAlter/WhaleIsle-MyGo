# Wisle → MyGo 发布、维护与系统集成验收清单

> Wisle 快照之后（至 `8ddbc8951dc`，2026-12-17）的 200 个 PR 分类与 MyGo 回填见 [增量对标台账](wisle-parity-delta-20261217.md)；本表行与状态未因此改写。

对照源为独立源码副本 Wisle **e06b372c7ecfbb69d0d2b15990ebff73658fb271**，目标是 MyGo **e6ab1feb** 加 codex/wisle-native-parity 当前工作树。W/M 分别指两树相对路径。编号不随排序改动，拆项用新编号。S＝入口追到实现；F＝实际运行的隔离夹具或进程；A＝可信最终候选在所需平台实机验收并有收据。S/F 不能冒充 A；只定向复验变动。

## 维护、配置及数据

| ID | Wisle 可达行为（W） | MyGo 证据（M） | 验收要求与当前状态 |
| --- | --- | --- | --- |
| REL-M01 | 独立 Windows x64 Launcher：src/main-launcher/index.js:249–291；electron-builder.launcher.yml:29–57。 | README.md:37；cmd/whaleisle/launcher_ui.go:123–149,385–400。内置维护页，managed_launcher.go 是同一桌面的停机入口；历史 0cf35a6b 明确删除独立目标及外部管理包（之前 da4b7d14 先移出 CI）。现存 ManagedDesktop 模型信号不证明最终包有独立入口。 | **未同等**。不直接回滚历史源码；需受当前签名与安装身份约束的新受管入口，再在主程序损坏时验证独立恢复。 |
| REL-M02 | 开关自动启动、失败留在 Launcher、可选退出：src/main/launcher-gate.js:128–157,408–466；src/main/ipc-launcher.js:193–195。 | internal/app/launcher/recovery.go:29–80；cmd/whaleisle/launcher_ui.go:307–309,379–382。Host 冷启、手工启动和故障恢复路径，进程边界不同。 | S。真包验首次、已有恢复记录、禁自启、手工启动、自动启动不夺焦点。 |
| REL-M03 | 停止/重启/退出确认、保护在途任务：src/main/app-lifecycle.js:232–300,364–399。 | cmd/whaleisle/launcher_ui.go:307–308；application_uninstall.go:29–70。 | S。分别验取消无副作用、确认后只停当前运行实例、Host 切换重新核对。 |
| REL-M04 | 插件取证、禁用疑似、单项启停/删除、完整重试：src/main/ipc-launcher.js:116–130,177–195。 | internal/app/launcher/diagnostics.go:45–65,121–186,206–240；internal/ui/launcher/startup_diagnostics.go:31–87。 | S。用合成故障验证收据过期拒绝、目标库存、完整重试；禁插件不能假装修了已损坏的内置 Host。 |
| REL-M05 | 保存启动失败日志：src/main/boot-log-dump.js:29–84；launcher-gate.js:51–107。 | cmd/whaleisle/launcher_ui.go:80–115；internal/ui/launcher/startup_diagnostics.go:49–63；internal/harness/logexport.go:59–111。工作台与诊断页都可手动保存；只导出当前内存尝试，不读历史。 | F：断开 Host 的合成失败从真实诊断页激活导出，确认未点击不导出、导出脱敏、恢复后不提供旧日志。真实系统保存对话框待验。 |
| REL-M06 | 枚举/安装选定发行桌面、取消/停止：src/main/ipc-launcher.js:157–175；src/launcher/launcher-service.js:338–369,409–425。 | cmd/whaleisle/host_bundle.go:20–94,109–149；internal/desktop/components/host_bundle.go:53–66,115–171。Mac 可离线装选 Host+Node，非独立桌面换版。 | S，部分对应。Mac 用两套可信 Host 包核对选择/取消和保护正运行实例；独立桌面换版仍未同等。 |
| REL-M07 | 受管/外部 Magpie、旧鲸桥迁移、模型同步、启停/升级/回退/卸载：src/launcher/magpie/service.js:126–180,343–364,577–629。 | internal/desktop/components/install.go:23–25,65–69；change.go:28–63,158–180；cmd/whaleisle/launcher_ui.go:225–285。原生 WhaleBridge 主要是 Windows x64。 | S，部分对应。缺核验过的同一产品资产/迁移契约，不能拿 Wisle 二进制替代。 |
| REL-M08 | 选择来源、独立技能目录、导入预览：src/main/ipc-launcher.js:143–147；src/renderer/launcher.html:245–270。 | cmd/whaleisle/first_run_import.go；launcher_ui.go:311–327；internal/desktop/importer/importer.go:47–92。 | S。合成老 profile 验源/目标、未选项、同名默认留目标，不读真实资料。 |
| REL-M09 | 导入确认、取消和失败恢复：src/main/ipc-launcher.js:149–155；src/main/launcher-gate.js:408–466；src/main/import-transaction.js。 | cmd/whaleisle/import_flow.go:54–94,235–248；first_run_import.go:98–102。确认前重验目标，有部分导入状态，非全部事务/取消语义已同等。 | S，部分对应。隔离验证取消零提交，失败后重开，且保留原配置并能真正打开迁来的会话。 |
| REL-M10 | 卸载命令和系统卸载登记：src/main/ipc-launcher.js:165；CODE_SIGNING_POLICY.md:9–16。 | cmd/whaleisle/application_uninstall.go:29–70；internal/ui/launcher/application_uninstall.go:13–26；scripts/nsis/payload-transaction.nsh:1130–1248。 | S。核对后启动 Windows 卸载器不等于完成；需真包确认、失败、保留数据另验 REL-A06。 |

## 更新、渠道与回退

| ID | Wisle 可达行为（W） | MyGo 证据（M） | 验收要求与当前状态 |
| --- | --- | --- | --- |
| REL-U01 | 启动、关于和 Launcher 的检查/版本目录：src/main/ipc-launcher.js:131–139,157–159；launcher-gate.js:109–140,408–466。 | internal/app/updater/center.go:766–875；cmd/whaleisle/updater_ui.go:103–136。查询、来源、错误都可达。 | S。验实际签名目录、失败保留既有列表、恢复刷新；不以离线夹具冒充实网。 |
| REL-U02 | GitHub/CNB、国内地区默认 CNB：src/launcher/release-source.js:13–29,68–78。 | internal/desktop/update/native_releases.go:136–159；internal/ui/launcher/panel.go:797–830。GitHub 有默认；CNB 无可信配置明示不可用。 | **托管阻断**。缺正式 MyGo CNB HTTPS 目录、匹配 Ed25519 签名、原件相同的安装制品及独立来源证据。 |
| REL-U03 | 系统/专用更新代理，失败不直连：src/main/system-proxy.js:15–16,72–145。 | internal/ui/launcher/update_proxy_preferences.go；internal/desktop/update/transport.go:22–119。无凭据 HTTP host:port；专用 env 优先；一次操作固定；组件/浏览器/模型不受影响。 | F：TestNativeUpdateProxyPreferencesEntry、TestSystemProxySelectionAndBypass。未访问真实代理。 |
| REL-U04 | 自动检查/后台下载，等用户同意安装：src/main/app-ready.js:590–611；src/main/update.js:1068–1102；src/main/launcher-gate.js:240–346。 | internal/app/updater/center.go:925–969,1290–1389；attention.go:217–250；cmd/whaleisle/updater_ui.go:70–98。 | S/F（控件和提示替身）。真签名制品验不抢焦点、通知回向、关闭/同意、是否真进入相同更新。 |
| REL-U05 | 完整/增量、受管 Launcher 仅完整：src/launcher/launcher-service.js:357–389；src/main/update.js:279–343。 | internal/desktop/update/native_releases.go:435–482；scripts/native-release-catalog.mjs:95–117,187–193。Windows 按哈希复用区块，不假定与 Wisle delta 字节兼容。 | S/F。需可信基版缓存验证成功复用、坏块、回落完整包并核最终哈希。Mac 不把 Windows 增量列为已支持。 |
| REL-U06 | 续传、ETag/If-Range 和取消：src/main/update.js:554–577,628–748。 | internal/desktop/update/resume.go、range.go:22–84；internal/app/updater/center.go:1133–1238、persistence.go:210–249。 | S/F（既有恢复夹具）。实机验暂停/重启恢复、损坏局部、取消，目录变化不替换已确认目标。 |
| REL-U07 | 指定历史版本／同版本维修／受管降级：src/main/ipc-launcher.js:157–163；src/launcher/runtime-install.js:192–205；src/main/update.js:1036–1059。 | internal/desktop/update/native_releases.go:394–404,505–526；scripts/nsis/payload-transaction.nsh:579–624。选择可信版，但拒绝旧软件降级；事务失败恢复不是手动降级。 | **未同等**；保持拒绝策略。需另定历史签名、撤销、可逆数据兼容，再实际验回退。 |
| REL-U08 | 平台签名政策，历史未签与摘要：CODE_SIGNING_POLICY.md:5–32。 | internal/desktop/update/native_catalog_signature.go；scripts/native-release-catalog.mjs；RELEASE-ACCEPTANCE.md。目录 Ed25519 与平台签名严格区分。 | F（精确字节、收据和比较）。生产公钥/签发和首次迁移实际客户端未运行。 |
| REL-U09 | 更新失败提示、重试、确认返回：src/renderer/update-center.html:14–43；src/main/launcher-gate.js:317–403。 | internal/ui/launcher/update_center.go；internal/app/updater/check.go:104–157；cmd/whaleisle/settings_about_update_test.go。 | S/F。实机分别留签名失败、暂停、准备好、取消安装与重试结果。 |

## 系统集成与辅助访问

| ID | Wisle 可达行为（W） | MyGo 证据（M） | 验收要求与当前状态 |
| --- | --- | --- | --- |
| REL-S01 | 单实例/协议/已有窗口的路由：package.json:93–105 宣告 wisle，src/main/index.js:179–195 实际申请注册，app-events.js:21–39 路由。 | cmd/whaleisle/main.go:2307–2358；third_party/mygo/internal/darwin/app.go:328；scripts/package-macos.mjs:141–148。独立产品标识。 | S。真包验冷启/已有窗口/坏链接及路由拒绝，不能以解析器证明 OS 登记。 |
| REL-S02 | 登录自启、不抢焦点、返回前台：src/main/app-ready.js:359；foreground.js:15–53；launcher-gate.test.js:593–628。 | cmd/whaleisle/main.go:2521–2537,2594–2667；third_party/mygo/internal/{windows,darwin,linux}/login.go。 | S/F（Wisle 前台策略夹具）。未注册开机项或触实际焦点。 |
| REL-S03 | 托盘、关闭藏入、首次提示、Mac Dock 菜单：src/main/tray.js:53–90；close-behavior.js:9–19；menu.js:169–188。 | cmd/whaleisle/desktop_tray.go:19–60,87–155,171–193；desktop_tray_menu.go。托盘/退出可达；Mac Dock 项和 Linux 面板需各验证。 | S/F（通知 shell seam）。真机验托盘每动作、隐藏与还原、关闭和系统菜单。 |
| REL-S04 | 最小化浮窗、跳转/批准/拒绝和角标：src/main/approval-monitor/index.js:169–180,258–299；popup.js:110,159–188。 | cmd/whaleisle/approval_notifications.go、system_notifications_activation.go:142–168。原生通知不能自行证明有等价常驻浮窗，动作用审批专项收据。 | S/F 按审批专项逐条，用真 OS 通知验证最小化、前台、点击返回及过期操作不送达。 |
| REL-S05 | 快捷键迁移及桌面/网页边界：src/main/shortcuts.js:158–196,272–284,452–514。 | cmd/whaleisle/settings_shortcuts.go；internal/shortcuts；third_party/mygo/ui/physical_shortcut.go。 | S。工作台内导航另列；另验托盘激活、OS IME、兼容页可用路径，不推断全局快捷键。 |
| REL-S06 | Launcher/审批/更新页 live-region 与对话框语义：src/renderer/launcher.html:17,74–82,251,362；approval-popup.html:16,51；update-center.html:14–23。 | third_party/mygo/internal/windows/surface_access.go:16–34、darwin/access.go:16–22、linux/surface_access.go:19；internal/ui/launcher/update_proxy_preferences.go。 | S/F；原生标签/错误控件不是读屏实测。需 Narrator/VoiceOver/Orca 逐个平台读回代理错误、维护和更新进度。 |
| REL-S07 | Windows 后台桌面控制面板：src/main/bg-desktop/control-window.js:58–129；src/renderer/bg-desktop-panel.html:18–75（RDP 子会话、权限与可见性）。 | cmd/whaleisle/desktop_tray_menu.go 的 Windows 显式入口及 desktop_companion{,_view}.go：独立原生工作区面板，无父窗；仅保留同一受管本地 Host、原会话库和工作区的当前会话及已打开标签。主窗收起时可独立查看和选择，失焦隐藏标题，显式打开或返回才聚焦主窗。 | **部分对齐**（桌面清单 WN-11 的独立 OS 会话、WN-12 的原生导航子集）：无 RDP 子会话/UAC、桌面嵌入、捕获或自动化输入；不宣称锁屏安全边界。F：TestNativeDesktopCompanionTrayToWorkbench 以真实菜单和原生控件、隔离窗口/Host 替身验证默认关闭、重复点击聚焦、主窗口不被自动唤起、失焦、显式返回和范围失效；隔离 Windows 真机的托盘、主窗最小化、焦点、锁屏/解锁和关闭仍未运行。 |
| REL-S08 | 媒体权限和通知/安装身份：src/main/media-permissions.js；system-notifications.js:10–21。 | cmd/whaleisle/system_notifications.go:37–55；internal/app/launcher/isolated.go；scripts/package-macos.mjs:127–141。 | S。真包验允许、拒绝、撤销、空设备；禁止触现有系统许可和资料。 |

## 最终制品验收

| ID | Wisle 路径（W） | MyGo 证据（M） | 阻断与下一步 |
| --- | --- | --- | --- |
| REL-A01 | 构建、解包程序 smoke、发布交接：.github/workflows/test.yml:128–206,256–302；release.yml:23–36,69–70。 | .github/workflows/native-release-candidates.yml、native-release-acceptance.yml；scripts/fetch-acceptance-inputs.mjs。两个工作流受同一受保护环境约束，信任同仓同分支同 SHA 及可信 run/attempt。 | F（语法/模拟来源）。需可信同源码材料、workflow ID、runner、准入证据。未触发 CI。 |
| REL-A02 | Windows 最终安装包、目录选择、程序与卸载登记版本：package.json:239–278 声明 x64 NSIS、目录和快捷方式（include 的生成目录未随固定副本）；src/launcher/runtime-install.js:192–208 是安装路径。解包 smoke 不在此充证。 | scripts/accept-windows-release.ps1、native-artifact-acceptance.mjs。核最终 EXE、实际安装文件、Host 和注册；clean/upgrade 收据必须含真实已安装 EXE 读回的版本、源码与目录信任。 | F：GUI EXE 离线询证绑定准确且拒绝 dirty 工作树；本地诊断 NSIS 实物已构建；同次 stage 原生 Windows 后台窗口、Host 与工作区基线实测通过（见下）。A 仍需 exact Windows x64 正式候选、独立公钥、同次 stage 和 fresh hosted job。 |
| REL-A03 | 两版升级及退让进程锁：src/launcher/runtime-install.js:192–205,326–336,660–673。 | scripts/accept-windows-release.ps1:43–73；scripts/nsis/payload-transaction.nsh:850–906。旧包装入后覆盖并比较已登记、所有权和新旧文件。 | A 未做。旧版 previous.exe 已以官方独立 SHA 实核（见下），仍需严格较新正式候选及与 clean 分离的空 hosted job。 |
| REL-A04 | 既有数据和会话、读回：README.md:165–171；src/main/data-import-session-meta.js；data-import-integrity.test.js。 | scripts/accept-windows-release.ps1:54–68 的两个 marker 只证明字节保留。真实数据路径为 internal/config、internal/store/session 与 Host。 | A 未做。必须使用该旧版在空测试 profile 真正保存偏好和测试会话，再覆盖，用新版实际读回；不以 marker 替代。 |
| REL-A05 | 失败后维修：src/launcher/runtime-install.js；src/main/update-recovery.test.js。 | scripts/nsis/payload-transaction.nsh:579–624,1027–1090；scripts/nsis/identity-fixture.ps1:189–230 为合成失败。 | S/既有夹具。两份真实包、受控失败、旧版可启动、旧注册与资料仍有效，均须单独证据。禁止强行删除旧资源。 |
| REL-A06 | 系统卸载与资料保留：package.json:260–277 声明桌面、开始菜单快捷方式和卸载器资源；src/main/ipc-launcher.js:165；CODE_SIGNING_POLICY.md:9–20；README.md:165–171。 | scripts/nsis/whaleisle.nsi:165–227 声明登记及快捷方式；payload-transaction.nsh:1130–1247。 | A 未做。隔离环境用真安装核对注册/通知/快捷方式和未知文件、真实测试资料保留。 |
| REL-A07 | macOS Apple Silicon DMG 和解包 smoke：package.json:279–297 声明 arm64 和不启用签名身份、Hardened Runtime、Gatekeeper 检查；.github/workflows/test.yml:256–302；release-macos-diagnostic.yml:12–72。 | scripts/package-macos.mjs；accept-macos-release.mjs。绑定 Apple Team、Host、签名预览、最终壳目录信任询证和 window.shown；窗口探针禁自动更新；目标 Intel/ARM64。 | F（真实编译壳离线询证、Mac 元数据）。缺各架构可信签发 run、Team 与实际 runner；未执行签名 DMG。 |
| REL-A08 | Mac 兼容实际 UI 和预览：.github/workflows/test.yml:362–402；src/main/preview-controller.js。 | native/macos-preview；scripts/macos-preview-bundle.mjs；accept-macos-release.mjs:25–49。 | A 未做。签名/存在/主窗口出现不能替代预览打开、本地测试页交互、返回主窗、销毁与辅助访问。 |
| REL-A09 | Linux 测试配置非桌面发行；Android 为独立伴侣 APK：.github/workflows/test.yml:305–360；release-android.yml:73–91；README.md:130–135。 | .github/workflows/main-quality.yml:383–417；scripts/package-preview-linux.sh。只有辅助包/交叉构建证据，未宣称 Linux 安装；无 MyGo 配套 Android 应用。 | Linux 需明确支持的桌面/运行时和安装，再验；Android 保留独立缺口，SSH/SFTP 不算。 |
| REL-A10 | 解包应用的 Host/UI/标题栏和 PTY 往返：scripts/run-packaged-smoke.mjs:25–39,86–126 默认运行 win-unpacked/*.exe 或 .app/Contents/MacOS/*，不是 NSIS、DMG 安装、升级或 OS 注册验收；qa:packaged 也默认同一定位，其 Setup 摘要与运行时核对不安装（scripts/run-packaged-p0.mjs:26–38,232–279）。 | Windows 收据只核安装哈希、Host 身份及离线信任，不启动工作台；Mac window.shown 不是 Host 就绪。脚本 scripts/qa-gate-zero-webview.ps1:134–143,197–207 可区分窗口与 host.ready，但非本轮最终制品。 | A 未做。需从刚安装 EXE/已签 DMG 用隔离 profile 等 host.ready、真实本地会话和 PTY 往返及窗口命中；禁自动更新，不消费现有账号。 |

## 本地盘点与继续入口

- 本轮只读盘点隔离树、原 MyGo、固定 Wisle 副本的项目根及其发行输出目录，未发现可绑定当前工作树的最终 EXE/签名 DMG，也未发现可立即复用的经核验旧版安装资产。原树有 rc.5 runtime/NSIS 输入，不等于候选。先前记录的官方 v0.3.1 安装包 SHA-256 是 d5679e5f97de815ff58c66fb15d7510ef0ab7bde4aea3c584fa87f2e047c89b6（NotSigned，非本轮验收），临时下载已回收，本轮未联网或查用户下载/真实资料。
- 本机仅见虚拟机计算服务，未见可用 Windows Sandbox、Hyper-V 管理入口或现成隔离 Windows。另一个 Dot 云机先前核实为 Linux，不能替代 Mac。正常个人 Windows/Wine/伪造 hosted 环境不算实机。
- [RELEASE-ACCEPTANCE.md](../scripts/RELEASE-ACCEPTANCE.md) 是具体入口：准备同仓同 SHA 材料→手动候选→隔离平台；Mac 还需可信签发 run，Windows 还需严格较旧的可信 EXE、独立构建及 clean/upgrade 收据。仅需配置公开 keyring、Team/可信 workflow ID 和摘要，审查不读取私钥。
- 每条欠缺闭环都保留 ID，只有留出所列证据、时间和来源才能改状态。安装、失败回滚、卸载、业务数据和读屏分别验证，不互相替代。

## 实物入口准备度（REL-A01/A02/A03/A07/P03）

- 在隔离工作树根运行 `node scripts/native-artifact-acceptance.mjs readiness` 可列出缺项。把可信本地资料的相对路径、来源角色/核验引用和各自独立哈希填入 [输入例](../scripts/readiness-inputs.example.json)，再用 `node scripts/native-artifact-acceptance.mjs readiness <本地输入.json>` 重查。缺来源或摘要不打开实物；本命令不向外请求、不生成平台验收收据。
- 报告分开列 Office 原料/已组装运行时（独立 tree SHA-256）、Windows 当前及严格较旧安装器与同次阶段身份、macOS DMG 与同候选签发前信任报告。独立可选验证 Ed25519 目录及旁签，不能替代 Authenticode、Apple 签名/公证或隔离安装/升级。首次本地盘点时，`C:\AI\artifacts` 只有无关性能目录；两工作树和固定参考的项目根及已有运行/发布输出目录未发现批准候选。后续已补齐的 Windows 旧制品与开发构建见下节；Office 已核原料和 macOS 原生环境缺项见 [材料证据](office-macos-materials-readiness.md)。未查个人目录，未运行来源未知的文件。

## Windows 实物推进：本地开发与正式验收分开

- **旧制品已补齐（REL-A03）**：[MyGo v0.3.1 官方发布](https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/tag/v0.3.1) 的 Windows 安装 EXE 为 197,448,291 字节；实际 SHA-256 `d5679e5f97de815ff58c66fb15d7510ef0ab7bde4aea3c584fa87f2e047c89b6` 与官方发布清单一致。发布方注明无 Authenticode，独立公开摘要证明该资产的字节一致，不是平台发布者签名。离线 `readiness` 已认定 `previous=offline-verified`；未执行旧安装器。它是 MyGo 旧版，不拿参考 Wisle 安装器代测。
- **开发构建输入已实核（REL-A02）**：保全该时点工作树内容后在无 `.git` 的隔离目录离线构建；基线 `e6ab1feb444b5e19545875ce5f093d61a3fe9d67`，364 项未提交记录，8,273 个普通文件，冻结清单树 SHA-256 `84250f1727dd6bdec1940e45b042a795dcc2a6b914d497dde98fee072c2f1994`。Go 1.27.4 产出桌面、预览与系统集成 EXE；固定 rc.5 Host 的裁剪阶段已校核 WASM Office 和 SenseVoice 依赖闭包。正式入口 `scripts/package.ps1 -StageOnly` 实际退出 `0`，该次 stage 以固定 Node 最后验证并生成 44,963 个物理文件、3,502 个链接的 NSIS 物理闭包 include。以 [NSIS 3.13 官方 ZIP](https://sourceforge.net/projects/nsis/files/NSIS%203/3.13/nsis-3.13.zip/download) 逐字节校对本地真实编译器及 319 个配套文件；编译器 SHA-256 `65343c225ec88393cc4453b0963caf63f763f42f48cb55736d51893ff2e29d4a`。只用公开夹具公钥；没有长期私钥或生产信任。
- **Windows 开发安装器已实际编译（REL-A02）**：核验过的 NSIS 3.13 使用该完整 stage 退出 `0`。`DO-NOT-INSTALL-WhaleIsle-MyGo-Setup-0.0.0-local-candidate.exe` 为 197,775,218 字节，SHA-256 `ba450d8874bcfcd858b77a0de104e74e136dfaa11ad238ad87186c58de8f2d02`；本地 `windows-local-candidate-evidence.json` 记录冻结源码、本次组件、开发包与官方旧包摘要。这证明能产出安装器，不证明它已被安装或升级。
- **Windows 实机运行已通过（REL-A02，F）**：2026-12-09，在本机 Windows x64 `10.0.26200` 后台用现有 [安装健康入口](../cmd/whaleisle-integration/main_windows.go#L21) 对同次 stage 实测（仅临时探针加强隔离环境，桌面与 rc.5 Host 的字节不变）。全程 74.589 秒，退出 `0`；`window.created` 0.411s、`host.ready` 59.281s、本地事件通道 59.387s、合成工作区基线 59.499s、Host 插件清单 74.396s。桌面 SHA-256 `c0dcd8e8656f275c52e95eeb8360d0f1a04bf8c4352a4a5d2e5330c3950b93eb`，Host `9c2670d3bce5275e0d1610272958121af87787bb`，实际附带 Node v24.20.0。Node 限在本次 loopback，审计只有护栏装载、没有拒绝项；没有真实账号、模型、SSH、活动桌面或安装器操作，不宣称系统防火墙级隔绝。
- **实机测试收口**：首次已创建原生窗口，但试具的 Windows preload 路径引号使 Node 在进入 Host 前报 `MODULE_NOT_FOUND`；核对原 Job 和合成 profile 回收后，先用附带 Node 预检修正路径，再做唯一有效完整运行。两次独占进程、合成 profile 和外层临时根均已核实回收；保留 `windows-native-stage-run-win-native-aab2eaf74bb2-validated.json` 与 `-cleanup.json`（原始会话资料不读取、不保留）。这不证明已装系统注册、真实用户会话恢复、WebView2 或跨版迁移。
- **正式状态不变（REL-A01/A02/A03/A04）**：`0.0.0-local-candidate` 指向本地开发材料，不是同仓受控新候选，版本也不是 `0.3.1` 的正式后继。未签发、安装、升级或启动 CI；Windows 正式仍缺清洁源码中严格较新的匹配候选、受控来源/独立信任与 clean/upgrade 分离的空 hosted job 及偏好和会话真实读回。

## 出厂插件反查跨账本

下列是反查后补列的**可达能力或发行合同**。参考构建声明、现行代码、隔离夹具和已安装制品的证据分别记录；不将局部原生入口视为完整等价。

| ID | Wisle 可达证据 | MyGo 已有范围 | 待证明的等价与限制 |
| --- | --- | --- | --- |
| REL-P01 | 云端工作台 dsh-cloud：package.json:186–188 随包，src/main/harness-controller.js:709–710 接入，vendor/dsh-cloud/client/client.js:10612–10643 注册云账户、模型同步和路由入口。vendor/dsh-cloud/README.md:10–18 单列空间、设备信任及混合执行。 | cmd/whaleisle/remote_view.go、internal/ui/remote/workspace_source.go 只读区分核实的本机 Host、SSH 镜像、SSH 转发和未知/未选，明确不是云。F：原 `TestGitWorkspaceRoutingDoesNotFallBack` 扩充实际来源卡、不额外 GET 和不露凭据；平台用量/充值及 REM-01～07 仍非云。 | 部分对应。已见外围 Wisle-Cloud 0.1.0 服务候选及协议文件，未见获准部署、MyGo OAuth/Space/Owner/Device/凭据储存合同，rc.5 Host 图无 dsh-cloud。真实账号、信任、混合执行和同步未接；详见 Host `CLD-01`～`CLD-07`，不得复用原云或同步真实凭据。 |
| REL-P02 | 通用悬浮面板坞 dsh-pad：package.json:182–185；src/main/harness-controller.js:732–733,762–765；vendor/dsh-pad/lib/client.js:4095–4117 同时注册全局坞、助手面板和会话输入桥；有拖动分区和交互定义。 | 桌面 `WN-13`：cmd/whaleisle/desktop_tool_dock{,_view}.go、internal/store/session/workspace_tool_dock.go，独立 Windows 托盘坞绑定本机 Host、客户端、工作区、会话和代次。可见 Files/Changes、查看已存同一 Host/Bot 的只读面板，失焦不读；只显式点击才进主窗。另经用户显式选择可上移／下移并独立保存同 Host/工作区/Bot 的坞顺序，不改原 Bot 顺序。F：原 `TestNativeDesktopCompanionTrayToWorkbench` 复用真实菜单、原生控件及合成持久化检验。 | 部分对应；WN-12 只是工作区导航，不能双计。未迁移自由分区/尺寸/浮球几何、任意脚本和 HTTP、后台模型、插件桥或真实 Windows 托盘/焦点；未触发真 Host/Bot。 |
| REL-P03 | Windows x64 独立 Office 运行时和随包技能：package.json:239–249，scripts/prepare-office-runtime.mjs:3–12，src/main/office-runtime.js:20–32,293–330；打包缺关键资源拒绝，非 Windows 不承诺该载体。固定源副本没有已经生成的 build/office-runtime，不是已安装包证据。 | scripts/package.ps1、office-runtime-carrier.mjs 与 native-artifact-acceptance.mjs 接受独立受信树 SHA 并绑定候选/实际安装的载体；build-release.ps1 编译同一 pin。internal/harness/office.go 仅从同安装、同 rc.5 Host 加载用 SHA 验证的载体，拒绝 cwd、任意覆盖和自改收据，普通及安全恢复挂载同一受限 schema。F：既有 TestPrepareIncludesOfficeOverlayWhenPayloadPresent 经数据预检和 Go 恢复路径，拒绝错误 pin、改动字节及同改收据；没有解释器执行。 | 部分对应。原树 rc.5 盘点有四组 Office 技能及 WASM，未见可信独立 Node/Python 载体或版本匹配的 Windows 原生 Kit；默认发布不声称拥有载体。需经核验的同源码 Office 素材及受保护 SHA，随后真实 Windows 新装/升级、清空 PATH 的恢复和无害文档验收。IM-02 与 Office-to-PDF 不替代。 |

其余反查不双计：dsh-project→PRJ、dsh-im→IM、dsh-whale→BOT、dsh-remote→REM、dsh-task-control→REL-M03/REL-U04，dsh-shared 是共享库。已有原生用量（internal/ui/usage/embedded.go）、平台会话（cmd/whaleisle/account_platform.go）、ACP 开关（cmd/whaleisle/settings_acp.go）及 DeepSeek TTS/ASR/OCR 设置（internal/ui/settings/deepseek_tools.go）是入口证据，不保证已打包/已启用或真实账户和付费业务已验。`sandbox:revoke` 为受环境限制的开发维护命令，固定副本无其已编译 ACL 模块，不当作随包桌面入口。`qa:caption-drag`、`qa:whale-contrast` 的命中/对比度和 REL-S06 的辅助语义是不同证据，不替代真系统读屏。
