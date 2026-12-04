# 根工作约束

- `C:/AI/Deepseek-Harness-Desktop` 只读，严禁写入；保留工作区未提交修改与真实用户数据。
- `C:/AI/WhaleIsle-MyGo` 保持在 `main`；任务在独立工作树与分支开发，完结经 PR 合入后删除工作树与本地分支。
- 日常编码工作台路径保持 0 常驻 WebView2，兼容网页能力仅按需显式单窗打开并在关闭时销毁。
- 改动后以 `-p 4` 运行受影响包测试及守卫包：`internal/archguard`、`internal/cicoverage`、`internal/errcopy`、`internal/uipurity`、`internal/ui/designguard`、`internal/ui/i18n`。
- 构建与验证复用用户级共享缓存，超 1 GiB 复制/打包前核验 C 盘剩余 >= 50 GiB；任务临时目录集中创建并在 finally/defer/t.Cleanup 回收（删前核对归属且不跟随联接）。
