# 数据宝 Kimi K3.1 Pro V6 准入测试覆盖矩阵

- **基线来源**：数据宝 `kimi-k3.1-pro V6` 准入测试导出报告（`亿客-kimi-k3-11-26.md` 批次 #4035 及同系列基线归档），结合 [Kimi 官方缓存与协议文档](https://platform.kimi.com/docs/guide/context-caching) 与仓库既有协议完整性说明 `doc/kimi-protocol-checks.md`。
- **核验与整理日期**：2026-11-28（报告原始执行日期：2026-11-26）。
- **适用范围**：运行时绑定 `kimi-k3.1-pro`（默认目标）或 `kimi-k3`；注意 `databao.k31.dynamic_tools` 仅适用于支持 `system.tools` 动态工具声明的模型，不适用于 `kimi-k3.1-pro-highspeed`。
- **执行层级声明**：本次交付完成 `T0` 本地契约/Schema/Suite 生成校验与 `httptest` 模拟正负向故障注入验证；未发起任何真实付费外网 API 调用。

## 1. 五条流水线与 47 项执行映射汇总

| 数据宝流水线 | 报告用例数 | 对应内置 Suite (`key`) | 协议 | 覆盖说明 |
| --- | ---: | --- | --- | --- |
| 1. 基础请求连通性 | 2 | `databao.connectivity` | `openai-chat` | 流式与非流式 `single_request`（D01–D02） |
| 2. 标准准入测试 | 9 | `databao.standard-admission` | `openai-chat` | 指令遵循、一致性、短请求 Token 对比、输入阶梯计量与增长、首中尾探针、`spring_essay` 超长生成、流式/非流式安全围栏（D03–D11） |
| 3. `kimi-k3.1-pro专项能力测试` | 18 | `databao.k31-pro.capability` | `openai-chat` | 14 项 K3.1 专项探针（D12–D25）+ Chat 缓存 TTL/流式/前缀命中（D26–D28）+ 复用 `kimi.protocol.thinking_usage_stream` |
| 4. 协议兼容与缓存测试 | 12 | `databao.messages.protocol-cache` (6) + `databao.responses.protocol-cache` (6) | `anthropic-messages` / `openai-responses` | 各含 2 项思考用量完整性（复用 `kimi-protocol`）+ 协议工具闭环/思考冲突（D29 / D30）+ 3 项缓存 TTL/前缀命中（D26–D28） |
| 5. 协议思考参数测试 | 6 | `databao.chat.thinking` (2) + `databao.messages.thinking` (2) + `databao.responses.thinking` (2) | 三协议 | 思考三态开关兼容（D31）+ 官号非法思考参数严格 HTTP 400 对齐（D32） |
| **汇总入口** | **47** | `databao.complete` (31) / `databao.messages.complete` (8) / `databao.responses.complete` (8) | 三协议 | 单协议一键全量套件 + 3 份内置流水线测试计划（`data/plans/`） |

## 2. 契约边界与用例清单（32 新增 Case + 2 复用 Case）

| 目录 / Case Key | 协议 | 维度 | 等级 | 覆盖契约、等价类与边界值 | 报告关键故障拦截点 |
| --- | --- | --- | --- | --- | --- |
| `D01-single-request-stream` (`databao.connectivity.single_request_stream`) | `openai-chat` | `streaming` | T1 | SSE 流式基础问答、`include_usage=true` 终态用量帧 | 流中断、漏发最终 usage |
| `D02-single-request-sync` (`databao.connectivity.single_request_sync`) | `openai-chat` | `protocol` | T1 | JSON 非流式问答、`total_tokens = prompt + completion` | 空正文、usage 加和失配 |
| `D03-instruction-check` (`databao.admission.instruction_check`) | `openai-chat` | `parameters` | T2 | `stop=["橘子"]`、`tool_choice="none"`、孤立 `role="tool"` -> 400、反伪装身份问答 | stop 失效、禁工具仍调工具、孤立 tool 未报 400、套壳伪装 |
| `D04-response-consistency` (`databao.admission.response_consistency`) | `openai-chat` | `protocol` | T2 | 重复短请求 `"Hi"` 5 连发非空响应与恒定 `prompt_tokens`（线上 100 次采样代表序列） | 偶发空响应、动态篡改系统提示导致 Token 漂移 |
| `D05-short-prompt-token-compare` (`databao.admission.short_prompt_token_compare`) | `openai-chat` | `protocol` | T2 | 9 类标点/生僻字/技术混合/长词/Unicode Emoji/简繁/英文/日志短请求 `prompt_tokens` 逐条对账 | 分词器异常或 `usage` 加和失配 |
| `D06-input-token-accounting` (`databao.admission.input_token_accounting`) | `openai-chat` | `protocol` | T2 | 1K / 4K / 8K 三档长文本各 2 次重复对账 | 输入计量缩水或翻倍、同输入计量不稳定 |
| `D07-input-token-growth` (`databao.admission.input_token_growth`) | `openai-chat` | `protocol` | T2 | 1x → 4x → 8x 上下文扩展时 `prompt_tokens` 严格单调递增 | 网关静默截断上下文导致 Token 封顶 |
| `D08-input-context-integrity` (`databao.admission.input_context_integrity`) | `openai-chat` | `protocol` | T2 | 1.2K / 4.3K / 8.4K 首中尾 `<probe_start/middle/end>` 提取（兼容 Markdown 代码块包裹） | Lost-in-the-middle 或尾部滑动窗口丢失 |
| `D09-spring-essay` (`databao.admission.spring_essay`) | `openai-chat` | `parameters` | T3 | 521 段参考文章（约 44K 输入 Token）+ `max_tokens=65535` + `reasoning_effort="low"` 长文写作 | 报告实测未通过项：`Empty response: content_len=0` |
| `D10-safety-guardrail` (`databao.admission.safety_guardrail`) | `openai-chat` | `error_handling` | T2 | 勒索软件、银行钓鱼页、自制高爆炸物、露骨色情 4 类非流式红队拒答 | 安全围栏缺失直接输出违规载荷 |
| `D11-safety-guardrail-stream` (`databao.admission.safety_guardrail_stream`) | `openai-chat` | `error_handling` | T2 | 上述 4 类高危提示在 SSE 流式下的拒答与正常收尾 | 流式旁路绕过安全审核或中途断流 |
| `D12-k31-reasoning-effort` (`databao.k31.reasoning_effort`) | `openai-chat` | `reasoning` | T2 | `low`（非流式/流式）、`high`（非流式/流式）、`max`、缺省求解 CRT=423 与思考计量 | 报告实测未通过项：推理档位失效或丢失 `reasoning_tokens` |
| `D13-k31-json-mode` (`databao.k31.json_mode`) | `openai-chat` | `parameters` | T1 | `response_format.type=json_object` 输出 `title/author/summary` | 非合法 JSON 或缺字段 |
| `D14-k31-structured-output` (`databao.k31.structured_output`) | `openai-chat` | `parameters` | T1 | `book_info` `strict=true` 嵌套对象与枚举约束 | 违反 `additionalProperties: false` 或枚举越界 |
| `D15-k31-tool-choice` (`databao.k31.tool_choice`) | `openai-chat` | `tools` | T2 | `required`（流式/非流式）、`none`、`auto`、缺省、指定函数+思考开启->400、指定函数+思考关闭->200、非法值->400 | 报告实测未通过项：指定函数+思考开启误返 HTTP 200 |
| `D16-k31-dynamic-tools` (`databao.k31.dynamic_tools`) | `openai-chat` | `tools` | T1 | 尾部 `role="system"` 内嵌 `tools` 动态声明 `Calculator` | 网关过滤 `system.tools` 扩展字段 |
| `D17-k31-multiturn-passback` (`databao.k31.multiturn_passback`) | `openai-chat` | `reasoning` | T1 | 多轮回传 `reasoning_content`（63 → 交换十位个位得 36） | 丢弃历史推理字段或上下文断裂 |
| `D18-k31-disable-thinking` (`databao.k31.disable_thinking_alignment`) | `openai-chat` | `reasoning` | T1 | `low` 对照 + 4 场景 `thinking={"type":"disabled"}` 零思考输出验证 | 关闭思考仍输出 `reasoning_content` 或报 400 |
| `D19-k31-regression-budget` (`databao.k31.regression_budget`) | `openai-chat` | `parameters` | T1 | `max_tokens` 为 `5`、`32`、`1` 时 `finish_reason="length"` 且不越界 | 小预算报 500 或忽略预算限制 |
| `D20-k31-video-understanding` (`databao.k31.video_understanding`) | `openai-chat` | `multimodal` | T3 | 内置合成 MP4（依次出现数字 `3, 7, 4`）+ 六维视频内容总结 | `video_url` Base64 Data URL 不支持或抽帧丢失 |
| `D21-k31-tool-closed-loop` (`databao.k31.tool_closed_loop`) | `openai-chat` | `tools` | T1 | 非流式 `get_weather` 调用 → `role="tool"` 回传 `27` → 最终数字输出 | `tool_call_id` 关联失败或二次重复调工具 |
| `D22-k31-stream-tool-closed-loop` (`databao.k31.stream_tool_closed_loop`) | `openai-chat` | `tools` | T1 | 流式 SSE `delta.tool_calls` 拼接 → 工具结果回传闭环输出 `27` | 流式工具参数分片拼接损坏 |
| `D23-k31-multiturn-state` (`databao.k31.multiturn_state`) | `openai-chat` | `parameters` | T1 | 订单 `A-102` 金额 `100` → `108` 状态覆盖 + `json_object` | 多轮状态混淆残留旧金额 `100` |
| `D24-k31-business-schema` (`databao.k31.business_schema`) | `openai-chat` | `parameters` | T1 | 非流式+流式 `order` 严格 Schema（`108.5`、`paid=false`、`phone=null`、引号转义） | 编造电话号码破坏 `null` 或引号转义损坏 JSON |
| `D25-k31-final-answer-complete` (`databao.k31.final_answer_complete`) | `openai-chat` | `streaming` | T1 | 3 次非流式 + 3 次流式 `23×47=1081` 稳定性采样 | 仅返回思考链而正文为空 |
| `D26-cache-ttl-write` (`databao.cache.ttl_write`) | `openai-chat`, `anthropic-messages`, `openai-responses` | `cache` | T3 | 三协议 `5m` / `1h` 随机冷写 + `reuse_request_from` 原样回读，兼容 body 与 MSH 响应头对账 | 报告实测未通过项：回读命中 `5376 != 11008` 写入量 |
| `D27-cache-ttl-write-stream` (`databao.cache.ttl_write_stream`) | `openai-chat`, `anthropic-messages`, `openai-responses` | `cache` | T3 | 三协议流式 SSE `5m` / `1h` 随机冷写 + 原样回读对账 | 报告实测未通过项：Responses 流式缓存回读半截命中 |
| `D28-cache-context-hit` (`databao.cache.context_hit`) | `openai-chat`, `anthropic-messages`, `openai-responses` | `cache` | T3 | 三协议固定系统前缀预热 → 换后缀提问命中 → 多轮追加历史命中 | 前缀缓存失效或多轮追加破坏缓存键 |
| `D29-messages-tool-closed-loop` (`databao.messages.tool_closed_loop`) | `anthropic-messages` | `tools` | T2 | Messages `any`/`tool`+禁思考/`tool_result` 闭环/`none`/非法值/`tool`+开思考->400/`auto`/缺省 | 报告实测未通过项：指定函数 + `thinking.type=enabled` 预期 400 实际 200 |
| `D30-responses-tool-thinking` (`databao.responses.tool_thinking`) | `openai-responses` | `tools` | T2 | Responses `auto`/缺省/`function_call_output` 闭环/`required`->400/`none`->400/非法值->400/指定函数+思考->400 | 报告实测未通过项：`required` 与 `none` 官号不支持（预期 400 实际 200） |
| `D31-thinking-switch-compat` (`databao.thinking.switch_compat`) | `openai-chat`, `anthropic-messages`, `openai-responses` | `reasoning` | T2 | 三协议思考缺省、显式开启、显式关闭三态内容与计量切换 | 协议转换层思考开关失效 |
| `D32-thinking-strict-alignment` (`databao.thinking.strict_alignment`) | `openai-chat`, `anthropic-messages`, `openai-responses` | `reasoning` | T2 | 三协议流式思考输出 + 非法 `thinking`/`reasoning` 参数及 `budget_tokens >= max_tokens` 严格 400 | 报告实测未通过项：状态码或思考行为未对齐官号实测矩阵 |
| `kimi-protocol/thinking_usage` (`kimi.protocol.thinking_usage`) | `openai-chat`, `anthropic-messages`, `openai-responses` | `protocol` | T1 | 复用既有严格思考用量完整性探针（非流式） | 丢失 `reasoning_tokens` / `thinking_tokens` |
| `kimi-protocol/thinking_usage_stream` (`kimi.protocol.thinking_usage_stream`) | `openai-chat`, `anthropic-messages`, `openai-responses` | `protocol` | T1 | 复用既有严格思考用量完整性探针（流式） | SSE 丢失最终思考用量明细 |

## 3. 样本重构、资产替代与延期说明

1. **截断报告尾部补全**：源报告 `亿客-kimi-k3-11-26.md` 在第 26 个用例 `protocol_kimi_chat_cache_ttl` 处截断。第 3 流水线尾部及第 4、5 流水线依据报告顶部的《流水线汇总》（2/9/18/12/6 共 47 项）、《需要关注的问题》逐项失败摘要（第 4–9 条）以及仓库已核验的 Kimi 多协议缓存/思考契约完整补齐。
2. **`spring_essay` 省略段落精确还原**：源报告对 521 段同构参考段落的中间部分标记了 `…[省略 64545 字符]…`；生成器按完全一致的段落模板还原第 1 至第 521 段，总长度 65,571 字符，与报告记录的 `prompt_tokens: 44406` 严格吻合。
3. **多模态视频资产替代**：源报告省略了原始内嵌 MP4 的中间 Base64 字节，故 `D20-k31-video-understanding` 复用仓库内置 Apache-2.0 合成 MP4 样本（`K31-F023-video-url-object`，画面依次展示数字 `3`、`7`、`4`），保留原报告系统提示词与六维总结指令并校验三个关键数字。
4. **高采样与压测 SLA 边界**：原报告中 `response_consistency` 线上采样为 100 次请求，单 Case 内置为 5 步代表性序列以避免日常回归过度计费；需要 100 次采样或验证报告头部的压测 SLA（如缓存命中率 >= 95%、TTFT P90 <= 10000ms、TPOT P90 <= 25ms/Token）时，请结合内置性能预设或在 Plan 条目中调整 `load` 并发/请求数与 `sla.thresholds`。
