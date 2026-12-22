# Web 开发入口

新增或修改页面前先读 [前端 UI 开发规范](../../doc/前端UI开发规范.md)，按 Ant Design Vue 默认组件、共享主题和列表模板组装页面。

Vue 3、TypeScript、Vite、Ant Design Vue。Node.js 24 与 pnpm 11.28.5；在本目录运行 `pnpm dev`、`pnpm test`、`pnpm run typecheck` 或 `pnpm build`。本地入口为 `/`（用户）和 `/admin/`（运营）；公网各有独立站点，见 [项目文档](../../doc/项目文档.md)。

开发和正式网页均连接服务端 API。Vite 的代理默认指向 `http://127.0.0.1:8080`，可用 `VITE_API_PROXY_TARGET` 覆盖。正式网页 API 使用同源；不要把凭据写进 `VITE_` 变量。

页面按 `src/modules` 懒加载；共享布局、界面和状态分别在 `src/layouts`、`src/components` 和 `src/workspace`，HTTP 契约集中在 `src/api`。界面行为分别维护在 [客户端使用说明书](../../doc/客户端使用说明书.md) 与 [运营端使用说明书](../../doc/运营端使用说明书.md)，对外接口见 [API 接入指南](../../doc/API接入指南.md)。测试、构建、真实浏览器联调的结论分别记录于 [每日开发日志](../../doc/开发日志.md)。
