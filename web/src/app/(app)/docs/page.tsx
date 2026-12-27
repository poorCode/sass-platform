import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { CodeBlock, TitledCard } from "@/components/ui";
import { errorCatalogEntries } from "@/lib/errorCatalog";
import { pageFetch } from "@/lib/consoleServer";
import { formatMoney, formatTokens } from "@/lib/format";
import { getRouteById } from "@/lib/routes";
import { DocsTabs, type DocsTab } from "./DocsTabs";
import type { ModelListResp } from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("docs")?.title,
};

// Request-time page: the model catalog is fetched on every request, so
// navigation blocks. A layout's `instant = false` does not cover child pages;
// opt this segment out of instant-navigation validation itself.
export const instant = false;

/** Public API base URL placeholder (docs/api/v1-contract.md §1). */
const API_BASE_URL = "https://api.<domain>/v1";

const CURL_EXAMPLE = `curl ${API_BASE_URL}/chat/completions \\
  -H "Authorization: Bearer sk-..." \\
  -H "Content-Type: application/json" \\
  -H "X-Client-Request-Id: trace-abc-123" \\
  -d '{"model":"gpt-x","messages":[{"role":"user","content":"hello"}]}'`;

const PYTHON_EXAMPLE = `from openai import OpenAI

client = OpenAI(
    base_url="${API_BASE_URL}",
    api_key="sk-...",
    default_headers={"X-Client-Request-Id": "trace-abc-123"},
)

resp = client.chat.completions.create(
    model="gpt-x",
    messages=[{"role": "user", "content": "hello"}],
)
print(resp.choices[0].message.content)`;

const NODE_EXAMPLE = `const res = await fetch("${API_BASE_URL}/chat/completions", {
  method: "POST",
  headers: {
    Authorization: "Bearer sk-...",
    "Content-Type": "application/json",
    "X-Client-Request-Id": "trace-abc-123",
  },
  body: JSON.stringify({
    model: "gpt-x",
    messages: [{ role: "user", content: "hello" }],
  }),
});
const data = await res.json();
console.log(data.choices[0].message.content);`;

const SSE_EXAMPLE = `curl -N ${API_BASE_URL}/chat/completions \\
  -H "Authorization: Bearer sk-..." \\
  -H "Content-Type: application/json" \\
  -d '{"model":"gpt-x","messages":[{"role":"user","content":"hi"}],"stream":true,"stream_options":{"include_usage":true}}'

# 流式响应为 SSE 帧，以 data: [DONE] 结束；usage chunk 带 choices: []：
# data: {"id":"chatcmpl-...","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":null}],"usage":null}
# data: {"id":"chatcmpl-...","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}
# data: [DONE]`;

const ERROR_ENVELOPE = `{
  "error": {
    "message": "human-readable message",
    "type": "invalid_request_error",
    "param": null,
    "code": "invalid_request",
    "request_id": "req_01H..."
  }
}`;

const RATE_LIMIT_EXAMPLE = `HTTP/1.1 429 Too Many Requests
Retry-After: 12
retry-after-ms: 12345
x-should-retry: true
x-ratelimit-limit-requests: 600
x-ratelimit-remaining-requests: 0
x-ratelimit-reset-requests: 12s
Content-Type: application/json

{"error":{"message":"Rate limit exceeded for requests per minute","type":"rate_limit_error","param":null,"code":"rate_limit_exceeded","request_id":"req_01H..."}}`;

function priceSummary(price: {
  input_price: number;
  output_price: number;
  cache_read_price: number | null;
}): string {
  const parts = [
    `输入 ${formatMoney(price.input_price)}`,
    `输出 ${formatMoney(price.output_price)}`,
  ];
  if (price.cache_read_price !== null) {
    parts.push(`缓存读取 ${formatMoney(price.cache_read_price)}`);
  }
  return `${parts.join(" / ")} / 1M tokens`;
}

/**
 * `/docs` — 接入文档与错误码 (console-ia §5.7, observability.md §7): static
 * Server Component with base info (Base URL, Bearer, x-request-id,
 * X-Client-Request-Id), quick-start tabs (curl / Python / Node, copyable code
 * blocks), SSE example, model & price table (from GET /models), error-code
 * table (from the generated error catalog, T-OBS-04) and rate-limit /
 * Retry-After / x-should-retry guidance.
 */
export default async function DocsPage() {
  const entries = errorCatalogEntries();
  const modelsRes = await pageFetch<ModelListResp>("/models?limit=100");
  const models = modelsRes.ok ? modelsRes.data.items : [];

  const tabs: DocsTab[] = [
    {
      id: "curl",
      label: "curl",
      content: <CodeBlock code={CURL_EXAMPLE} language="bash" title="非流式对话" />,
    },
    {
      id: "python",
      label: "Python",
      content: <CodeBlock code={PYTHON_EXAMPLE} language="python" title="OpenAI Python SDK" />,
    },
    {
      id: "node",
      label: "Node",
      content: <CodeBlock code={NODE_EXAMPLE} language="javascript" title="fetch" />,
    },
  ];

  return (
    <PageContainer width="narrow">
      <TitledCard title="基础信息">
        <div className="flex flex-col gap-3 text-sm leading-6 text-muted">
          <dl className="grid grid-cols-[120px_1fr] gap-x-3 gap-y-2 rounded-xl bg-default px-4 py-3">
            <dt className="text-muted">Base URL</dt>
            <dd className="min-w-0 break-all font-mono text-xs text-foreground">{API_BASE_URL}</dd>
            <dt className="text-muted">认证</dt>
            <dd className="text-foreground">
              请求头 <code className="font-mono text-xs">Authorization: Bearer sk-...</code>（控制台「API Key」页面创建）
            </dd>
            <dt className="text-muted">x-request-id</dt>
            <dd className="text-foreground">
              每个响应（含错误与流式首帧之前）都带{" "}
              <code className="font-mono text-xs">x-request-id</code>；排查问题时凭它在控制台「调用记录」中检索。
            </dd>
            <dt className="text-muted">X-Client-Request-Id</dt>
            <dd className="text-foreground">
              可选请求头（ASCII，≤512 字符），合法时原样回显在响应头，便于串联客户端链路。
            </dd>
          </dl>
          <p>
            端点：<code className="font-mono text-xs">POST /v1/chat/completions</code>、
            <code className="mx-1 font-mono text-xs">POST /v1/embeddings</code>、
            <code className="mx-1 font-mono text-xs">GET /v1/models</code>、
            <code className="mx-1 font-mono text-xs">GET /v1/models/{"{id}"}</code>。
          </p>
        </div>
      </TitledCard>

      <TitledCard title="快速开始">
        <div className="flex flex-col gap-3">
          <DocsTabs tabs={tabs} />
          <p className="text-sm leading-6 text-muted">
            响应头含 <code className="font-mono text-xs">x-request-id</code> 与{" "}
            <code className="font-mono text-xs">x-ratelimit-*</code>；响应体为{" "}
            <code className="font-mono text-xs">chat.completion</code> 对象。
          </p>
        </div>
      </TitledCard>

      <TitledCard title="流式（SSE）示例">
        <div className="flex flex-col gap-3">
          <CodeBlock code={SSE_EXAMPLE} language="bash" title="stream: true" wrap />
          <p className="text-sm leading-6 text-muted">
            流式请求以 <code className="font-mono text-xs">data: [DONE]</code> 结束；携带{" "}
            <code className="font-mono text-xs">stream_options.include_usage: true</code>{" "}
            时在结束前追加一个 <code className="font-mono text-xs">choices: []</code> 的 usage chunk。流中途错误帧同样使用统一错误
            envelope，并带 <code className="font-mono text-xs">request_id</code>。
          </p>
        </div>
      </TitledCard>

      <TitledCard title="模型与价格">
        {models.length === 0 ? (
          <p className="text-sm leading-6 text-muted">暂无可调用模型（模型目录加载失败或为空），请稍后重试。</p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-sm" aria-label="模型与价格表">
              <thead className="text-xs text-muted">
                <tr>
                  <th className="py-2 pr-4 font-medium">模型（model）</th>
                  <th className="py-2 pr-4 font-medium">提供方</th>
                  <th className="py-2 pr-4 font-medium">上下文窗口</th>
                  <th className="py-2 pr-4 font-medium">输出上限</th>
                  <th className="py-2 pr-4 font-medium">当前价格</th>
                  <th className="py-2 font-medium">状态</th>
                </tr>
              </thead>
              <tbody>
                {models.map((model) => (
                  <tr key={model.id} className="border-t border-divider align-top">
                    <td className="py-2 pr-4 font-mono text-xs">{model.model_name}</td>
                    <td className="py-2 pr-4">{model.provider}</td>
                    <td className="py-2 pr-4 tabular-nums">{formatTokens(model.context_window)}</td>
                    <td className="py-2 pr-4 tabular-nums">{formatTokens(model.max_output_tokens)}</td>
                    <td className="py-2 pr-4">{model.price ? priceSummary(model.price) : "—"}</td>
                    <td className="py-2">{model.status === "deprecated" ? "已弃用" : model.status === "active" ? "可用" : model.status}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </TitledCard>

      <TitledCard title="错误码表">
        <div className="flex flex-col gap-3">
          <p className="text-sm leading-6 text-muted">
            错误响应的统一 envelope：
          </p>
          <CodeBlock code={ERROR_ENVELOPE} language="json" title="错误 envelope" />
          <p className="text-sm leading-6 text-muted">
            排查时请优先记录响应头 <code className="font-mono text-xs">x-request-id</code>
            ，在「调用记录」中按 request_id 搜索并查看错误码中文说明与建议动作。
          </p>
          <div id="error-codes" className="overflow-x-auto">
            <table className="w-full text-left text-sm" aria-label="错误码表">
              <thead className="text-xs text-muted">
                <tr>
                  <th className="py-2 pr-4 font-medium">HTTP</th>
                  <th className="py-2 pr-4 font-medium">code</th>
                  <th className="py-2 pr-4 font-medium">中文说明</th>
                  <th className="py-2 pr-4 font-medium">建议动作</th>
                  <th className="py-2 font-medium">可重试</th>
                </tr>
              </thead>
              <tbody>
                {entries.map((entry) => (
                  <tr key={entry.code} id={`error-${entry.code}`} className="border-t border-divider align-top">
                    <td className="py-2 pr-4 tabular-nums">{entry.status}</td>
                    <td className="py-2 pr-4 font-mono text-xs">{entry.code}</td>
                    <td className="py-2 pr-4">{entry.description}</td>
                    <td className="py-2 pr-4">{entry.action}</td>
                    <td className="py-2">{entry.retryable ? "是" : "否"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </TitledCard>

      <TitledCard title="限流与重试">
        <div className="flex flex-col gap-3 text-sm leading-6 text-muted">
          <p>
            每个可计量的响应（成功与 429）带 OpenAI 风格配额头：
            <code className="mx-1 font-mono text-xs">x-ratelimit-limit-requests</code>、
            <code className="mx-1 font-mono text-xs">x-ratelimit-remaining-requests</code>、
            <code className="mx-1 font-mono text-xs">x-ratelimit-reset-requests</code>、
            <code className="mx-1 font-mono text-xs">x-ratelimit-limit-tokens</code>、
            <code className="mx-1 font-mono text-xs">x-ratelimit-remaining-tokens</code>、
            <code className="mx-1 font-mono text-xs">x-ratelimit-reset-tokens</code>。
          </p>
          <ul className="list-disc pl-5">
            <li>
              429/503 响应带 <code className="font-mono text-xs">Retry-After</code>（整数秒 ≥ 1）与{" "}
              <code className="font-mono text-xs">retry-after-ms</code>（毫秒）。
            </li>
            <li>
              <code className="font-mono text-xs">x-should-retry</code>：<code className="font-mono text-xs">quota_exceeded</code>{" "}
              与所有 4xx（408/409/429 除外）为 <code className="font-mono text-xs">false</code>；限流/上游类为{" "}
              <code className="font-mono text-xs">true</code> 或省略。
            </li>
            <li>
              重试顺序：先看 <code className="font-mono text-xs">x-should-retry</code>，再看{" "}
              <code className="font-mono text-xs">retry-after-ms</code>，再看{" "}
              <code className="font-mono text-xs">Retry-After</code>，否则指数退避 + 抖动。
            </li>
            <li>
              429 的三种原因靠 <code className="font-mono text-xs">code</code> 区分：
              <code className="mx-1 font-mono text-xs">rate_limit_exceeded</code>（RPM/TPM 超限，退避重试）、
              <code className="mx-1 font-mono text-xs">concurrency_limit_exceeded</code>（并发超限，稍后重试）、
              <code className="mx-1 font-mono text-xs">quota_exceeded</code>
              （月度 token 额度用尽，重试无意义，次月 UTC 1 日重置）。
            </li>
            <li>
              v1 不做 <code className="font-mono text-xs">Idempotency-Key</code>：POST 非幂等，重试可能产生重复调用与重复计量；
              只应为尚未开始处理的失败请求重试。
            </li>
          </ul>
          <CodeBlock code={RATE_LIMIT_EXAMPLE} language="http" title="429 响应示例" wrap />
        </div>
      </TitledCard>
      <TitledCard title="数据处理说明">
        {/* 对外说明文本：docs/operations/audit-and-privacy.md §6.1 原文（T-AUD-15）。 */}
        <p className="text-sm leading-6 text-muted">
          {"删除 Organization / Project 会移除组织与项目元数据（软删 30 天后硬删，API Key 立即失效）。UsageEvent、UsageAggregate、CallRecord 与审计事件作为计量与安全审计事实数据，按各自保留期继续保留（UsageEvent/UsageAggregate/审计 24 个月、CallRecord 90 天），不随租户删除而删除；它们不与活租户提供任何服务，仅用于对账与安全审计。"}
        </p>
        <ul className="mt-4 list-disc space-y-1 pl-5 text-sm leading-6 text-muted">
          <li>数据存储于单一区域，不做多区域/多活部署。</li>
          <li>不收集请求/响应内容：应用日志不记 body/SSE 帧；CallRecord 无 body/IP/UA。</li>
          <li>计量事件只存 token 与元数据，不落金额。</li>
          <li>不主动做跨境数据传输：部署区域即数据所在区域，无跨境复制。</li>
        </ul>
      </TitledCard>
    </PageContainer>
  );
}
