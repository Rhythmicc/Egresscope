import { useEffect, useState } from "react";
import { ArrowClockwise, Copy, Key, ShieldCheck, Trash } from "@phosphor-icons/react";
import { toast } from "@/components/motion/animated-toast-stack";
import { CopyButton } from "@/components/motion/copy-button";
import { api } from "../../api";
import "./proxy-access.css";

async function copyText(value) {
  if (!navigator.clipboard?.writeText) throw new Error("当前浏览器不支持复制，请手动选择复制。");
  try { await navigator.clipboard.writeText(value); }
  catch { throw new Error("复制失败，请允许浏览器访问剪贴板或手动选择复制。"); }
}

const formatTimestamp = (ts) => ts
  ? new Intl.DateTimeFormat("zh-CN", {
      timeZone: "Asia/Shanghai",
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      hour12: false,
    }).format(new Date(ts * 1000))
  : "尚未使用";

export function AgentAccessPanel() {
  const [agent, setAgent] = useState(null);
  const [freshToken, setFreshToken] = useState("");
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");

  const load = async (signal) => {
    setLoading(true);
    setError("");
    try {
      const res = await api.agentAccess(signal ? { signal } : {});
      if (!signal?.aborted) setAgent(res.agent);
    } catch (failure) {
      if (!signal?.aborted) setError(failure.message);
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  };

  useEffect(() => {
    const controller = new AbortController();
    load(controller.signal);
    return () => controller.abort();
  }, []);

  const updatePolicy = async (patch, label) => {
    setBusy(true);
    setMessage("");
    setError("");
    try {
      const res = await api.updateAgentAccess(patch);
      setAgent(res.agent);
      setMessage(label);
      toast.success(label);
    } catch (failure) {
      setError(failure.message);
      toast.error(failure.message);
    } finally {
      setBusy(false);
    }
  };

  const handleRotateToken = async () => {
    setBusy(true);
    setMessage("");
    setError("");
    try {
      const res = await api.rotateAgentToken();
      setAgent(res.agent);
      setFreshToken(res.token || "");
      setMessage("已生成新的 AI Agent 专用令牌（明文仅展示这一次，请立即复制保存）。");
      toast.success("新 AI Agent 令牌已生成");
    } catch (failure) {
      setError(failure.message);
      toast.error(failure.message);
    } finally {
      setBusy(false);
    }
  };

  const handleRevokeToken = async () => {
    if (!window.confirm("确认吊销当前 AI Agent 令牌？已配置的远程 CLI / MCP 将立即失效。")) return;
    setBusy(true);
    setMessage("");
    setError("");
    try {
      const res = await api.revokeAgentToken();
      setAgent(res.agent);
      setFreshToken("");
      setMessage("AI Agent 令牌已吊销。");
      toast.success("令牌已吊销");
    } catch (failure) {
      setError(failure.message);
      toast.error(failure.message);
    } finally {
      setBusy(false);
    }
  };

  const origin = typeof window !== "undefined" ? window.location.origin : "https://proxy.example.com";
  const tokenPlaceholder = freshToken || "<YOUR_EGA_TOKEN>";
  const cliEnvSnippet = `export EGRESSCOPE_GATEWAY_URL="${origin}"\nexport EGRESSCOPE_AGENT_TOKEN="${tokenPlaceholder}"`;
  const mcpSnippet = JSON.stringify({
    mcpServers: {
      "egresscope-gateway": {
        command: "/Applications/Egresscope.app/Contents/MacOS/egresscoped",
        args: ["mcp"],
        env: {
          EGRESSCOPE_GATEWAY_URL: origin,
          EGRESSCOPE_AGENT_TOKEN: tokenPlaceholder,
        },
      },
    },
  }, null, 2);

  return (
    <section className="panel proxy-access" aria-labelledby="agent-access-title">
      <div className="proxy-access-head">
        <div>
          <h2 id="agent-access-title">AI Agent 远程接入</h2>
          <p>通过受限 Bearer 令牌让 Claude Code、Codex、Antigravity 安全纳管网关分流与选路（自动隐藏订阅交付密钥）</p>
        </div>
        <div className="proxy-config-actions">
          <button
            className="filter-button"
            disabled={loading || busy}
            onClick={async () => {
              try {
                await copyText(cliEnvSnippet);
                toast.success("CLI 环境变量已复制到剪贴板");
              } catch (e) {
                toast.error(e.message);
              }
            }}
          >
            <Copy aria-hidden="true" />复制 CLI 变量
          </button>
          <button
            className="filter-button"
            disabled={loading || busy}
            onClick={async () => {
              try {
                await copyText(mcpSnippet);
                toast.success("MCP 配置已复制到剪贴板");
              } catch (e) {
                toast.error(e.message);
              }
            }}
          >
            <Copy aria-hidden="true" />复制 MCP 配置
          </button>
          <button className="filter-button" disabled={loading || busy} onClick={() => load()}>
            <ArrowClockwise aria-hidden="true" />刷新
          </button>
        </div>
      </div>

      {loading && <p role="status">正在读取 AI Agent 授权配置…</p>}
      {error && <p className="proxy-feedback proxy-error" role="alert">{error}</p>}
      {message && <p className="proxy-feedback" role="status">{message}</p>}

      {agent && (
        <>
          <div className="proxy-listeners" style={{ marginBottom: 20 }}>
            <article className="proxy-listener">
              <span>接入总开关</span>
              <strong>{agent.enabled ? "已允许接入" : "已关闭"}</strong>
              <small>关闭后所有携带 Agent 令牌的请求立即返回 403。</small>
              <button
                className="filter-button"
                disabled={busy}
                onClick={() => updatePolicy({ enabled: !agent.enabled }, agent.enabled ? "已关闭 AI Agent 接入" : "已开启 AI Agent 接入")}
              >
                <ShieldCheck aria-hidden="true" />{agent.enabled ? "关闭接入" : "开启接入"}
              </button>
            </article>

            <article className="proxy-listener">
              <span>防断网自动回滚</span>
              <strong>{agent.autoRollback ? "已开启保护" : "未启用"}</strong>
              <small>规则应用或切换策略组后自动校验网关外网连通性，失败自动回滚快照。</small>
              <button
                className="filter-button"
                disabled={busy || !agent.enabled}
                onClick={() => updatePolicy({ autoRollback: !agent.autoRollback }, agent.autoRollback ? "已关闭自动回滚" : "已开启防断网自动回滚")}
              >
                {agent.autoRollback ? "关闭回滚" : "开启回滚"}
              </button>
            </article>

            <article className="proxy-listener">
              <span>高危变更权限</span>
              <strong>{agent.allowHighRisk ? "允许高危变更" : "默认锁定"}</strong>
              <small>控制是否允许删除订阅/组合、重置全部规则集或删除离线地区库。</small>
              <button
                className="filter-button"
                disabled={busy || !agent.enabled}
                onClick={() => updatePolicy({ allowHighRisk: !agent.allowHighRisk }, agent.allowHighRisk ? "已恢复高危操作锁定" : "已放行高危变更权限")}
              >
                {agent.allowHighRisk ? "锁定高危操作" : "允许高危变更"}
              </button>
            </article>
          </div>

          <h3>专用 Bearer 令牌</h3>
          <article className="proxy-account">
            <div className="proxy-field">
              <span>网关地址</span>
              <code>{origin}</code>
              <CopyButton
                value={origin}
                showLabel
                labels={{ copy: "复制", copied: "已复制" }}
                onCopy={() => toast.success("网关地址已复制")}
                aria-label="复制网关地址"
                className="h-8 rounded-lg px-2.5 text-xs"
              />
            </div>
            <div className="proxy-field">
              <span>令牌状态</span>
              <code>
                {freshToken
                  ? freshToken
                  : agent.tokenConfigured
                    ? `${agent.tokenPrefix}（最近使用：${formatTimestamp(agent.lastUsedAt)}）`
                    : "尚未签发令牌"}
              </code>
              <div className="proxy-field-actions">
                {freshToken && (
                  <CopyButton
                    value={freshToken}
                    showLabel
                    labels={{ copy: "复制令牌", copied: "已复制" }}
                    onCopy={() => toast.success("AI Agent 令牌已复制到剪贴板")}
                    aria-label="复制新生成的令牌"
                    className="h-8 rounded-lg px-2.5 text-xs"
                  />
                )}
                <button className="filter-button" disabled={busy} onClick={handleRotateToken}>
                  <Key aria-hidden="true" />{agent.tokenConfigured ? "轮换令牌" : "生成令牌"}
                </button>
                {agent.tokenConfigured && (
                  <button className="filter-button danger-link" disabled={busy} onClick={handleRevokeToken}>
                    <Trash aria-hidden="true" />吊销
                  </button>
                )}
              </div>
            </div>
          </article>
        </>
      )}
    </section>
  );
}
