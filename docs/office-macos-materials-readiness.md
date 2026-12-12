# Office 与 macOS 发布材料盘点

核验日期：2026-12-09。这里只记录可复用材料和阻断，不是发行许可、已签名产物或实机验收记录。发布门禁仍以 [RELEASE-ACCEPTANCE.md](../scripts/RELEASE-ACCEPTANCE.md) 为准。

## Windows Office 选装载体

| 材料 | 已核实的结果 | 状态 |
| --- | --- | --- |
| 解释器、轮子缓存 | 相邻 `Deepseek-Harness-Desktop/build/office-runtime-cache` 内的 16 个目标文件都按只读 Wisle 参考 `vendor/deepseek-harness/scripts/primary-runtime/lock.json` 重新核了实际 SHA-256：Node 24.22.3、CPython 3.12.14、4 个 win-amd64 wheel、10 个通用 wheel。Node、Python 的锁哈希也与 [Node.js 官方发布](https://nodejs.org/en/blog/release/v24.22.3/#shasums) 和 [Astral 发布资产](https://github.com/astral-sh/python-build-standalone/releases/expanded_assets/20260901) 相符。 | 原始材料可复用，不用再下载这 16 个文件。 |
| 本地已生成解释器树 | 相邻 `Deepseek-Harness-Desktop/build/office-runtime/primary-runtime` 包含 win32/x64 Node、CPython、pnpm 11.28.5 与 14 个 Python 包；两个 exe 都是 x64 PE。树采用 MyGo 散列规则计算的**观察值**为 `9a3f3128b712dbf0245e155ba797315512fccc2413888dfaa6be59b1d65bad14`。生产者字段是 Wisle 的 `0.2.3-alpha.2`。 | 不是独立批准的 MyGo 树 pin；不复制到当前运行时。 |
| pnpm | [npm 官方 11.28.5 版本元数据](https://registry.npmjs.org/pnpm/11.28.5) 的 SHA-512 SRI 与参考 `pnpm-lock.yaml` 相同。 | 已证实取得途径；未下载或执行 pnpm。 |
| 随附 MyGo Host | 0.2.2-rc.5 的 `tool-workspace-dependencies`、`skill-office` 和 `office-kit` 三个编译入口与四份 Office 技能齐全。Office Kit 基包是 0.2.3，但其依赖目录只有 WASM，没有 win32-x64 原生子包。 | 现有 Host 仍不能通过原生 Office 载体门禁。 |
| 原生 Windows Kit | [npm 官方 0.2.3 版本元数据](https://registry.npmjs.org/@deepseek-ai%2flibreoffice-kit-win32-x64/0.2.3) 与参考锁的 SRI 相符；一次临时下载的 74,312,660 字节也实际命中 SRI，压缩档 SHA-256 `828cb7935e49827bf381f3af8441281e5ff748b6a4fa65a68e049f2c21b91cd2`。纯归档读取确认 799 个普通文件、原生 `built` /`win32-x64` 引擎描述及 `bin/dsoffice.exe` 的 x64 PE 头；未发现链接或越界成员。包内有 23 个脚本后缀成员，且包清单声明 scripts。 | 仅完成来源与内容检查。按本轮限制，未解包、安装、执行、加入 Host 或把它作为批准后的输入；临时文件已清理。 |

[Office 合同](../scripts/office-runtime-carrier.mjs) 同时要求独立批准的 `primary-runtime/` 树摘要、同一次构建的 rc.5 Host 原生 Kit 和技能、以及真实 stage 收据。缓存中单件的发布方哈希、参考版的 `payloadDigest`、上表记录的本机树观察值，都不能替代 MyGo 的独立批准值。下一次由获准的材料流程生成并固定 MyGo 树摘要，将原生 Kit 纳入同版本发行 Host 的闭合运行时图，再走 `primary-runtime` 和 `staged-runtime` 两级 readiness。最后还要在真实隔离 Windows 环境验证工作区依赖、技能及恢复。

## macOS

- 环境管理实际枚举并连接了两台：一台 Windows，一台 Linux x86_64。没有 Darwin 执行环境；Linux 云机无 Xcode、`xcrun`、`codesign`、`hdiutil` 或 `spctl`。在已核对的发布材料位置未发现 DMG、预签报告、Darwin Ghostty 动态库或已签预览 helper。
- [MyGo v0.3.1 发布资产](https://github.com/ChisaAlter/WhaleIsle-MyGo/releases/expanded_assets/v0.3.1) 没有 DMG。[GitHub 托管 runner](https://docs.github.com/en/actions/reference/runners/github-hosted-runners) 提供 Intel 和 arm64 macOS；这不是当前已连接的环境，也未发起 CI。
- Windows 上只对 `package-macos.mjs`、`macos-native-artifacts.mjs`、`accept-macos-release.mjs` 做了语法解析。实际材料仍需每种架构匹配的 Darwin Host 与 Node、固定 Ghostty dylib、已签名的 `preview-helper.app`、同候选构建的 `pre-sign.json`、签发流程提供的确切 DMG、独立团队 ID 与目录公钥。最终签名、[Apple 公证](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution) 和窗口/预览应按正式验收区分，不可用静态检查替代。

不传材料运行 `node scripts/native-artifact-acceptance.mjs readiness` 已确认 Office 与 macOS 均为 `missing`、`platformAcceptance: not-run`、`publicationAuthorized: false`。没有伪造输入，没有访问签名私钥、打开真实 Office 文档、运行下载物、启动 Host 或触发发布。
