# 2026-12-15 对话轮次生命周期与错误展示

## 目标

1. Hub 不再用 `A2A_TURN_TIMEOUT` 截断一轮对话；轮次按上游 A2A Agent
   的完成/失败/取消状态结束。
2. 失败消息持久化 `error_code` 与 `error_message`，会话页在回复失败时
   展示两者。
3. 收敛上下文行为：上游任务只有在上游结束时才结束；本地取消/超时
   主动 `CancelTask`，避免 A2A context 被遗留任务占用。

## 范围

- 删除 `A2A_TURN_TIMEOUT` 配置及 A2A 客户端/聊天服务/Lark 机器人上的
  Hub 侧轮次超时。保留 Agent Card 的 `A2A_CARD_TIMEOUT`；HTTP 客户端不设
  整体超时，由调用 context 控制。
- `messages` 增加 `error_message` 列（SQLite 0008 / PostgreSQL 0006），
  消息 DTO 增加 `error_message` 字段。
- 轮次失败时用统一规则计算 `error_code` / `error_message`（API 错误码 +
  可读原因），SSE `error` 事件与持久化记录一致。
- 本地取消或调用方 context 结束时，若已拿到上游 task id，尽力调用
  `CancelTask`。
- 前端消息 schema 解析失败字段；`MessageItem` 用 `role="alert"` 展示
  错误码与原因；实时错误提示也显示错误码。

## 验证

- Go：`go test -race -count=1 ./...`（包含新的上游延迟完成、错误详情持久化、
  SSE 错误原因测试）。
- 前端：`make web-check`（新增 schema 与 MessageItem 失败态测试）。
- 发布：构建新镜像，更新 `.49` 配置（移除 `A2A_TURN_TIMEOUT`）、滚动
  重启，跑 `90-verify-a2a-hub.sh`。
