import { ExternalLink } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { CodeBlock, CopyButton } from "@/components/ui/misc";
import { TBody, TD, TH, THead, TR, Table } from "@/components/ui/table";
import { fetchOpenAPISpec } from "@/lib/api";

type SampleTab = "curl" | "typescript" | "kotlin" | "go";

const endpoints: [string, string, string][] = [
  ["GET", "/api/health", "轻量健康检查（仅做 DB SELECT 1 连通性探测，不扫描日志表）"],
  ["GET", "/api/settings", "读取日志清理周期、保留天数、上次清理结果及图片存储信息"],
  ["PUT", "/api/settings", "更新日志保留天数与清理周期（持久化到 SQLite 并立即重置定时器）"],
  ["POST", "/api/cleanup", "立即执行一次过期日志与孤儿图片清理"],
  ["POST", "/api/images", "上传图片附件：multipart/form-data 字段 file（png/jpeg/webp/gif，最大 10MB），后端自动等比缩放到 ≤1080px 并转为有损 WebP（q=80）"],
  ["GET", "/api/images/{id}", "读取图片附件内容"],
  ["POST", "/api/logs", "写入日志：单条 JSON 对象或 JSON 数组批量上报（可选 images: [id]），返回 {\"inserted\": n}"],
  ["GET", "/api/logs", "查询日志：app / version / platform / device_id / level(阈值) / tag / trace_id / q / from / to / has_images / limit / offset，按时间倒序"],
  ["DELETE", "/api/logs/{id}", "删除单条日志"],
  ["DELETE", "/api/logs", "按查询条件批量删除，至少需要一个筛选条件"],
  ["POST", "/api/heartbeat", "上报心跳：按 (app, instance_id) 覆盖保存最新快照"],
  ["GET", "/api/heartbeats", "查询心跳：app / status(online|stale|offline) / health(ok|degraded|error)"],
  ["DELETE", "/api/heartbeats/{app}/{instanceId}", "删除一条心跳记录"],
  ["GET", "/api/overview", "按应用聚合：在线实例数、1h/24h 的 error/warn 计数、最新版本、最近一条报错"],
  ["GET", "/api/meta", "筛选项：apps / versions / platforms / tags"],
  ["GET", "/openapi.yaml", "OpenAPI 3.0 规范（YAML）"],
  ["GET", "/openapi.json", "OpenAPI 3.0 规范（JSON）"],
];

const logFields: [string, string, string][] = [
  ["app", "string", "必填，应用标识"],
  ["level", "string", "必填，debug | info | warn | error"],
  ["message", "string", "必填，日志正文"],
  ["version", "string", "应用版本"],
  ["platform", "string", "平台，如 android / ios / linux"],
  ["device_id", "string", "设备或安装实例标识"],
  ["tag", "string", "业务标签"],
  ["stack", "string", "异常堆栈"],
  ["duration_ms", "number", "耗时毫秒"],
  ["trace_id", "string", "链路追踪 ID"],
  ["extra", "object", "任意 JSON 附加信息"],
  ["images", "string[]", "通过 POST /api/images 上传返回的图片 ID 列表（最多 10 张）"],
  ["timestamp", "number", "客户端毫秒时间戳，缺省取服务端时间"],
];

const heartbeatFields: [string, string, string][] = [
  ["app", "string", "必填，应用标识"],
  ["instance_id", "string", "实例标识，缺省 default"],
  ["status", "string", "ok | degraded | error，缺省 ok"],
  ["interval_sec", "number", "上报周期秒数，缺省 60"],
  ["version / platform / host", "string", "版本、平台、主机名"],
  ["uptime_sec", "number", "已运行秒数"],
  ["message", "string", "当前状态说明"],
  ["metrics", "object", "任意 JSON 指标快照"],
];

function buildSamples(base: string) {
  const curl = `BASE=${base}

# 单条日志
curl -X POST "$BASE/api/logs" -H 'Content-Type: application/json' -d '{
  "app": "demo-app",
  "version": "1.0.0",
  "platform": "android",
  "device_id": "pixel-8",
  "level": "error",
  "tag": "network",
  "message": "request failed: /api/login 500",
  "trace_id": "trace-123",
  "extra": {"url": "/api/login", "status": 500}
}'

# 批量日志
curl -X POST "$BASE/api/logs" -H 'Content-Type: application/json' -d '[
  {"app": "demo-app", "level": "info", "message": "app started"},
  {"app": "demo-app", "level": "warn", "message": "slow request", "duration_ms": 1200}
]'

# 上传截图并绑定到日志
IMG_ID=$(curl -s -X POST "$BASE/api/images" -F "file=@screenshot.png" | jq -r '.id')
curl -X POST "$BASE/api/logs" -H 'Content-Type: application/json' -d "{
  \"app\": \"demo-app\",
  \"level\": \"error\",
  \"tag\": \"screenshot\",
  \"message\": \"页面布局错位\",
  \"images\": [\"$IMG_ID\"]
}"

# 心跳
curl -X POST "$BASE/api/heartbeat" -H 'Content-Type: application/json' -d '{
  "app": "demo-app",
  "instance_id": "node-1",
  "version": "1.0.0",
  "platform": "linux",
  "host": "router",
  "status": "ok",
  "interval_sec": 60,
  "uptime_sec": 3600,
  "metrics": {"cpu": 0.12, "mem_mb": 42}
}'

# 查询
curl "$BASE/api/logs?app=demo-app&level=warn&limit=20"
curl "$BASE/api/logs?trace_id=trace-123"
curl "$BASE/api/heartbeats?status=online"
curl "$BASE/api/overview"`;

  const typescript = `const BASE = "${base}";

type LogPayload = {
  app: string;
  level: "debug" | "info" | "warn" | "error";
  message: string;
  version?: string;
  platform?: string;
  device_id?: string;
  tag?: string;
  stack?: string;
  duration_ms?: number;
  trace_id?: string;
  extra?: Record<string, unknown>;
  timestamp?: number;
};

export async function sendLogs(logs: LogPayload | LogPayload[]) {
  const res = await fetch(\`\${BASE}/api/logs\`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(logs),
  });
  if (!res.ok) throw new Error(await res.text());
  return res.json() as Promise<{ inserted: number }>;
}

export function startHeartbeat(app: string, instanceId = "default", intervalSec = 60) {
  const startedAt = Date.now();
  const tick = () =>
    fetch(\`\${BASE}/api/heartbeat\`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        app,
        instance_id: instanceId,
        status: "ok",
        interval_sec: intervalSec,
        uptime_sec: Math.floor((Date.now() - startedAt) / 1000),
        timestamp: Date.now(),
      }),
    }).catch(() => undefined);
  void tick();
  return setInterval(tick, intervalSec * 1000);
}`;

  const kotlin = `import okhttp3.Call
import okhttp3.Callback
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import org.json.JSONObject
import java.io.IOException

object LogDuck {
    private const val BASE = "${base}"
    private val client = OkHttpClient()
    private val json = "application/json; charset=utf-8".toMediaType()

    fun sendLog(
        app: String,
        level: String,
        message: String,
        traceId: String? = null,
        extra: JSONObject? = null,
    ) {
        val body = JSONObject().apply {
            put("app", app)
            put("level", level)
            put("message", message)
            put("timestamp", System.currentTimeMillis())
            traceId?.let { put("trace_id", it) }
            extra?.let { put("extra", it) }
        }
        val request = Request.Builder()
            .url("\$BASE/api/logs")
            .post(body.toString().toRequestBody(json))
            .build()
        client.newCall(request).enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) = Unit
            override fun onResponse(call: Call, response: Response) {
                response.close()
            }
        })
    }

    fun sendHeartbeat(app: String, instanceId: String = "default", uptimeSec: Long) {
        val body = JSONObject().apply {
            put("app", app)
            put("instance_id", instanceId)
            put("status", "ok")
            put("interval_sec", 60)
            put("uptime_sec", uptimeSec)
        }
        val request = Request.Builder()
            .url("\$BASE/api/heartbeat")
            .post(body.toString().toRequestBody(json))
            .build()
        client.newCall(request).enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) = Unit
            override fun onResponse(call: Call, response: Response) {
                response.close()
            }
        })
    }
}`;

  const go = `package logduck

import (
	"bytes"
	"encoding/json"
	"net/http"
	"time"
)

const baseURL = "${base}"

type Log struct {
	App       string         \`json:"app"\`
	Level     string         \`json:"level"\`
	Message   string         \`json:"message"\`
	Version   string         \`json:"version,omitempty"\`
	Platform  string         \`json:"platform,omitempty"\`
	DeviceID  string         \`json:"device_id,omitempty"\`
	Tag       string         \`json:"tag,omitempty"\`
	Stack     string         \`json:"stack,omitempty"\`
	TraceID   string         \`json:"trace_id,omitempty"\`
	Extra     map[string]any \`json:"extra,omitempty"\`
	Timestamp int64          \`json:"timestamp,omitempty"\`
}

func post(path string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	resp, err := http.Post(baseURL+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

func SendLog(l Log) error {
	if l.Timestamp == 0 {
		l.Timestamp = time.Now().UnixMilli()
	}
	return post("/api/logs", l)
}

func SendHeartbeat(app, instanceID string, uptimeSec int64) error {
	return post("/api/heartbeat", map[string]any{
		"app":         app,
		"instance_id": instanceID,
		"status":      "ok",
		"interval_sec": 60,
		"uptime_sec":  uptimeSec,
	})
}`;

  return { curl, typescript, kotlin, go };
}

export function DocsView() {
  const base = window.location.origin;
  const samples = useMemo(() => buildSamples(base), [base]);
  const [tab, setTab] = useState<SampleTab>("curl");
  const [spec, setSpec] = useState("");

  useEffect(() => {
    void fetchOpenAPISpec()
      .then((data) => setSpec(JSON.stringify(data, null, 2)))
      .catch(() => undefined);
  }, []);

  const tabs: [SampleTab, string][] = [
    ["curl", "curl"],
    ["typescript", "TypeScript"],
    ["kotlin", "Android Kotlin"],
    ["go", "Go"],
  ];

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h2 className="text-lg font-semibold">API 文档</h2>
          <p className="mt-1 font-mono text-xs text-muted-foreground">Base URL {base} · 免鉴权</p>
        </div>
        <div className="flex gap-2">
          <a href="/openapi.yaml" target="_blank" rel="noreferrer">
            <Button variant="outline" size="sm">
              openapi.yaml
              <ExternalLink />
            </Button>
          </a>
          <a href="/openapi.json" target="_blank" rel="noreferrer">
            <Button variant="outline" size="sm">
              openapi.json
              <ExternalLink />
            </Button>
          </a>
        </div>
      </div>

      <Card>
        <CardHeader>
          <CardTitle>接口一览</CardTitle>
        </CardHeader>
        <CardContent>
          <Table>
            <THead>
              <TR>
                <TH className="w-20">方法</TH>
                <TH className="w-72">路径</TH>
                <TH>说明</TH>
              </TR>
            </THead>
            <TBody>
              {endpoints.map(([method, path, desc]) => (
                <TR key={`${method} ${path}`}>
                  <TD>
                    <Badge variant={method === "GET" ? "secondary" : method === "DELETE" ? "destructive" : "default"}>
                      {method}
                    </Badge>
                  </TD>
                  <TD className="font-mono text-xs">{path}</TD>
                  <TD className="text-sm text-muted-foreground">{desc}</TD>
                </TR>
              ))}
            </TBody>
          </Table>
        </CardContent>
      </Card>

      <div className="grid gap-4 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>日志字段</CardTitle>
          </CardHeader>
          <CardContent>
            <Table>
              <THead>
                <TR>
                  <TH className="w-44">字段</TH>
                  <TH className="w-20">类型</TH>
                  <TH>说明</TH>
                </TR>
              </THead>
              <TBody>
                {logFields.map(([name, type, desc]) => (
                  <TR key={name}>
                    <TD className="font-mono text-xs">{name}</TD>
                    <TD className="text-xs text-muted-foreground">{type}</TD>
                    <TD className="text-sm text-muted-foreground">{desc}</TD>
                  </TR>
                ))}
              </TBody>
            </Table>
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>心跳字段</CardTitle>
          </CardHeader>
          <CardContent>
            <Table>
              <THead>
                <TR>
                  <TH className="w-44">字段</TH>
                  <TH className="w-20">类型</TH>
                  <TH>说明</TH>
                </TR>
              </THead>
              <TBody>
                {heartbeatFields.map(([name, type, desc]) => (
                  <TR key={name}>
                    <TD className="font-mono text-xs">{name}</TD>
                    <TD className="text-xs text-muted-foreground">{type}</TD>
                    <TD className="text-sm text-muted-foreground">{desc}</TD>
                  </TR>
                ))}
              </TBody>
            </Table>
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardHeader className="flex-row items-center justify-between gap-2">
          <CardTitle>最小接入示例</CardTitle>
          <div className="flex gap-1">
            {tabs.map(([key, label]) => (
              <Button key={key} variant={tab === key ? "default" : "outline"} size="sm" onClick={() => setTab(key)}>
                {label}
              </Button>
            ))}
          </div>
        </CardHeader>
        <CardContent className="space-y-2">
          <div className="flex justify-end">
            <CopyButton text={samples[tab]} />
          </div>
          <CodeBlock code={samples[tab]} className="max-h-[520px] overflow-y-auto" />
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="flex-row items-center justify-between gap-2">
          <CardTitle>OpenAPI 3.0 规范</CardTitle>
          <CopyButton text={spec} label="复制 JSON" />
        </CardHeader>
        <CardContent>
          <details>
            <summary className="cursor-pointer text-sm text-muted-foreground">展开完整 openapi.json</summary>
            <CodeBlock code={spec || "加载中…"} className="mt-2 max-h-[520px] overflow-y-auto" />
          </details>
        </CardContent>
      </Card>
    </div>
  );
}
