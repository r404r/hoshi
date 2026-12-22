# Hoshi 文档索引

本文档索引帮助区分产品说明、行为规范、兼容性参考和测试记录。涉及行为变更时，先更新对应规范，再实现并验证。

## 产品与使用

- [`../README.md`](../README.md)：项目介绍、安装、配置入口和用户使用说明。
- [`configuration.md`](configuration.md)：配置字段及其优先级。
- [`terminal-interaction.md`](terminal-interaction.md)：终端选择器、确认、队列及交互布局约定。
- [`theme.md`](theme.md)：终端主题和颜色语义。

## Agent、工具和会话

- [`tool-activity-design.md`](tool-activity-design.md)：**工具调用界面的产品设计基线与分阶段实施计划**。后续工具 UI 开发以此为准。
- [`harness.md`](harness.md)：工具权限模式、执行边界和安全说明。
- [`pi-tool-ui-compatibility.md`](pi-tool-ui-compatibility.md)：Pi 工具 UI 的参考行为及 Hoshi 兼容实现记录；是参考文档，不覆盖工具活动设计基线。
- [`pi-harness-compatibility.md`](pi-harness-compatibility.md)：Harness、工具调度及其他 Pi 兼容性差异。
- [`session-compatibility.md`](session-compatibility.md)：会话格式与跨客户端互操作。

## 工程记录与专项设计

- [`maintenance-review.md`](maintenance-review.md)：维护评审记录。
- [`website-web-acceptance.md`](website-web-acceptance.md)：官网三语与主题、内嵌 Web 服务和跨工作区索引的验收证据及待补缺口。
- [`voice_mode_design.md`](voice_mode_design.md)：语音模式设计记录。
- [`voice_mode_test_report.md`](voice_mode_test_report.md)：语音模式测试记录。

## 文档关系约定

1. 产品设计文档描述预期体验和验收标准。
2. 兼容性文档记录外部项目行为与当前实现差异。
3. Harness 文档描述执行权限和安全边界；UI 设计不得改变这些边界。
4. 用户 README 保持精简，通过链接指向深入规范。
5. 新增文档应登记在本索引；移动文档时同步更新相对链接。
