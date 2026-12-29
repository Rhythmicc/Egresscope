import { useEffect, useMemo, useState } from "react";
import {
  ArrowClockwise,
  ArrowLineUp,
  ArrowUp,
  ArrowDown,
  CheckCircle,
  DotsSixVertical,
  GitBranch,
  MagnifyingGlass,
  PencilSimple,
  Plus,
  ShieldCheck,
  SlidersHorizontal,
  Trash,
  WarningCircle,
  X,
} from "@phosphor-icons/react";
import { api } from "../../api";
import { Tabs, TabsList, TabsTrigger } from "@/components/motion/tabs";

const DEMO_MODE = import.meta.env.DEV || import.meta.env.VITE_DEMO_MODE === "true";

const emptyRuleSet = {
  name: "",
  url: "",
  policy: "",
  enabled: true,
  interval: 86400,
  behavior: "classical",
  format: "text",
};

const GUIDED_RULE_TYPES = [
  { value: "DOMAIN-SUFFIX", label: "域名后缀 (DOMAIN-SUFFIX)", placeholder: "example.com" },
  { value: "DOMAIN", label: "精确域名 (DOMAIN)", placeholder: "api.example.com" },
  { value: "DOMAIN-KEYWORD", label: "域名关键词 (DOMAIN-KEYWORD)", placeholder: "openai" },
  { value: "IP-CIDR", label: "IP 网段 (IP-CIDR)", placeholder: "192.168.10.0/24" },
  { value: "DST-PORT", label: "目标端口 (DST-PORT)", placeholder: "443" },
  { value: "PROCESS-NAME", label: "进程名称 (PROCESS-NAME)", placeholder: "curl" },
];

const DEMO_RULE_WORKSPACE = {
  revision: 4,
  appliedRevision: 4,
  dirty: false,
  counts: { ruleSets: 14, enabledRuleSets: 13, customRules: 3 },
  availablePolicies: [
    "🚀 节点选择",
    "🎯 全球直连",
    "🛑 全球拦截",
    "💬 Ai平台",
    "🇺🇸 美国",
    "🇯🇵 日本",
    "🎮 游戏平台",
    "📹 油管视频",
    "🎥 奈飞视频",
    "📺 哔哩哔哩",
    "🌏 国内媒体",
    "DIRECT",
    "REJECT",
  ],
  fallbackRules: [
    { type: "GEOIP", matcher: "CN", policy: "🎯 全球直连", content: "GEOIP,CN,🎯 全球直连" },
    { type: "MATCH", matcher: "", policy: "🐟 漏网之鱼", content: "MATCH,🐟 漏网之鱼" },
  ],
  customRules: [
    { id: "cr-1", enabled: true, placement: "before", type: "DOMAIN", matcher: "github.com", policy: "DIRECT", content: "DOMAIN,github.com,DIRECT", note: "内网镜像直连" },
    { id: "cr-2", enabled: true, placement: "before", type: "DOMAIN-SUFFIX", matcher: "openai.com", policy: "💬 Ai平台", content: "DOMAIN-SUFFIX,openai.com,💬 Ai平台", note: "OpenAI 固定走 AI 组" },
    { id: "cr-3", enabled: false, placement: "after", type: "IP-CIDR", matcher: "10.10.0.0/16", policy: "DIRECT", content: "IP-CIDR,10.10.0.0/16,DIRECT", note: "实验室网段" },
  ],
  ruleSets: [
    ["rs-lan", "局域网", "LocalAreaNetwork.list", "🎯 全球直连", true, "classical", "text"],
    ["rs-ad", "广告拦截", "BanAD.list", "🛑 全球拦截", true, "classical", "text"],
    ["rs-ai", "AI 平台", "ai.list", "💬 Ai平台", true, "classical", "text"],
    ["rs-apple", "苹果服务", "Apple.list", "🎯 全球直连", true, "classical", "text"],
    ["rs-google", "谷歌服务", "Google.list", "🚀 节点选择", true, "classical", "text"],
    ["rs-yt", "YouTube", "YouTube.list", "📹 油管视频", true, "classical", "text"],
    ["rs-nf", "Netflix", "Netflix.list", "🎥 奈飞视频", true, "classical", "text"],
    ["rs-bili", "哔哩哔哩", "Bilibili.list", "📺 哔哩哔哩", true, "classical", "text"],
    ["rs-steam", "Steam", "Steam.list", "🎮 游戏平台", true, "classical", "text"],
    ["rs-epic", "Epic", "Epic.list", "🎮 游戏平台", true, "classical", "text"],
    ["rs-netease", "网易云音乐", "NetEaseMusic.list", "🎯 全球直连", true, "classical", "text"],
    ["rs-cnmedia", "国内媒体", "ChinaMedia.list", "🌏 国内媒体", true, "classical", "text"],
    ["rs-gfw", "GFW 列表", "ProxyGFWlist.list", "🚀 节点选择", true, "classical", "text"],
    ["rs-legacy", "旧版测试集", "test.mrs", "🇺🇸 美国", false, "domain", "mrs"],
  ].map(([id, name, path, policy, enabled, behavior, format]) => ({
    id,
    providerId: `demo-${id}`,
    name,
    url: `https://raw.githubusercontent.com/ACL4SSR/ACL4SSR/master/Clash/${path}`,
    policy,
    enabled,
    interval: 86400,
    behavior,
    format,
  })),
};

const shanghaiTime = (timestamp) =>
  timestamp
    ? new Intl.DateTimeFormat("zh-CN", {
        timeZone: "Asia/Shanghai",
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        hour12: false,
      }).format(new Date(timestamp * 1000))
    : "尚无记录";

const sourceHost = (url) => {
  try {
    return new URL(url).hostname;
  } catch {
    return "无效地址";
  }
};

function parseGuidedRule(content = "") {
  const parts = String(content).split(",").map((part) => part.trim());
  const supported = new Set(GUIDED_RULE_TYPES.map((item) => item.value));
  if (parts.length >= 3 && supported.has(parts[0].toUpperCase())) {
    return {
      mode: "guided",
      ruleType: parts[0].toUpperCase(),
      matcher: parts[1],
      policy: parts[2],
      extra: parts.slice(3).join(","),
    };
  }
  return {
    mode: "raw",
    ruleType: "DOMAIN-SUFFIX",
    matcher: "",
    policy: "",
    extra: "",
  };
}

function buildRuleContent(editor) {
  if (editor.mode === "raw") {
    return String(editor.content || "").trim();
  }
  const parts = [editor.ruleType, String(editor.matcher || "").trim(), String(editor.policy || "").trim()];
  if (editor.extra && String(editor.extra).trim()) {
    parts.push(String(editor.extra).trim());
  }
  return parts.join(",");
}

export function RulesPage({ canManage }) {
  const [workspace, setWorkspace] = useState(null);
  const [tab, setTab] = useState("sets");
  const [query, setQuery] = useState("");
  const [policyFilter, setPolicyFilter] = useState("all");
  const [statusFilter, setStatusFilter] = useState("all");
  const [message, setMessage] = useState("");
  const [isError, setIsError] = useState(false);
  const [busy, setBusy] = useState(false);
  const [dragId, setDragId] = useState(null);
  const [dragOverId, setDragOverId] = useState(null);
  const [setEditor, setSetEditor] = useState(null);
  const [customEditor, setCustomEditor] = useState(null);
  const [github, setGithub] = useState(null);
  const [githubEditor, setGithubEditor] = useState(null);
  const [syncBusy, setSyncBusy] = useState(false);
  const [traceTarget, setTraceTarget] = useState("");
  const [traceBusy, setTraceBusy] = useState(false);
  const [traceResult, setTraceResult] = useState(null);
  const [traceError, setTraceError] = useState("");

  const runTrace = async (event) => {
    if (event) event.preventDefault();
    const target = traceTarget.trim();
    if (!target) return;
    setTraceBusy(true);
    setTraceError("");
    try {
      if (DEMO_MODE) {
        setTraceResult({
          target,
          host: target.replace(/^https?:\/\//i, "").split("/")[0].split(":")[0],
          dnsMode: "fake-ip",
          matchedRule: "RULE-SET,egresscope-ai,💬 Ai平台",
          policy: "💬 Ai平台",
          chains: ["💬 Ai平台", "🇺🇸 美国", "🇺🇸 美国智能", "US-West-01"],
          finalOutbound: "US-West-01",
        });
      } else {
        setTraceResult(await api.traceRoute({ target }));
      }
    } catch (error) {
      setTraceResult(null);
      setTraceError(error.message || "分流诊断失败");
    } finally {
      setTraceBusy(false);
    }
  };

  const load = async () => {
    try {
      setWorkspace(await api.ruleWorkspace());
      setIsError(false);
    } catch (error) {
      if (DEMO_MODE) {
        setWorkspace((current) => current || DEMO_RULE_WORKSPACE);
      } else {
        setMessage(error.message);
        setIsError(true);
      }
    }
  };

  useEffect(() => {
    load();
    api.githubSync().then(setGithub).catch(() => {});
  }, []);

  const run = async (action, success, demoMutator = null) => {
    setBusy(true);
    setMessage("");
    setIsError(false);
    try {
      if (DEMO_MODE && demoMutator && workspace) {
        setWorkspace((current) => {
          const next = demoMutator(current);
          const rev = (current.revision || 1) + 1;
          return {
            ...next,
            revision: rev,
            dirty: next.appliedRevision !== rev,
            counts: {
              ruleSets: (next.ruleSets || []).length,
              enabledRuleSets: (next.ruleSets || []).filter((item) => item.enabled).length,
              customRules: (next.customRules || []).length,
            },
          };
        });
        setMessage(success);
        return true;
      }
      await action();
      await load();
      setMessage(success);
      return true;
    } catch (error) {
      setMessage(error.message);
      setIsError(true);
      return false;
    } finally {
      setBusy(false);
    }
  };

  const openGithubEditor = () =>
    setGithubEditor({
      repo: github?.repo || "",
      branch: github?.branch || "",
      path: github?.path || "",
      token: "",
      tokenConfigured: Boolean(github?.tokenConfigured),
    });

  const saveGithubConfig = async (event) => {
    event.preventDefault();
    setSyncBusy(true);
    setMessage("");
    setIsError(false);
    try {
      const result = await api.saveGithubSync({
        repo: githubEditor.repo,
        branch: githubEditor.branch,
        path: githubEditor.path,
        token: githubEditor.token || undefined,
      });
      setGithub(result);
      setGithubEditor(null);
      setMessage("GitHub 同步配置已保存。");
    } catch (error) {
      setMessage(error.message);
      setIsError(true);
    } finally {
      setSyncBusy(false);
    }
  };

  const runGithubSync = async (action, confirmText) => {
    const prompt = confirmText || (action === "push" ? "推送会用本地自定义规则覆盖 GitHub 文件，继续吗？" : "");
    if (prompt && !window.confirm(prompt)) return;
    setSyncBusy(true);
    setMessage("");
    setIsError(false);
    try {
      const result = action === "push" ? await api.githubSyncPush() : await api.githubSyncPull();
      await load();
      setGithub(await api.githubSync());
      setGithubEditor(null);
      setMessage(
        action === "push"
          ? `已推送到 GitHub：${result.branch} @ ${result.commitSha || "—"}，共 ${result.count} 条规则。`
          : `已从 GitHub 拉取 ${result.customRules} 条规则，点击「应用更改」后生效。`,
      );
    } catch (error) {
      setMessage(error.message);
      setIsError(true);
    } finally {
      setSyncBusy(false);
    }
  };

  const allRuleSets = workspace?.ruleSets || [];
  const allCustomRules = workspace?.customRules || [];
  const beforeRules = useMemo(() => allCustomRules.filter((rule) => rule.placement !== "after"), [allCustomRules]);
  const afterRules = useMemo(() => allCustomRules.filter((rule) => rule.placement === "after"), [allCustomRules]);

  const policyOptions = useMemo(() => {
    const list = [...(workspace?.availablePolicies || [])];
    for (const builtin of ["DIRECT", "REJECT"]) {
      if (!list.includes(builtin)) list.push(builtin);
    }
    for (const item of allRuleSets) {
      if (item.policy && !list.includes(item.policy)) list.push(item.policy);
    }
    return list;
  }, [workspace?.availablePolicies, allRuleSets]);

  const policyPills = useMemo(() => {
    const counts = new Map();
    for (const item of allRuleSets) {
      const policy = item.policy || "未指定";
      counts.set(policy, (counts.get(policy) || 0) + 1);
    }
    return [...counts.entries()].sort((a, b) => b[1] - a[1]);
  }, [allRuleSets]);

  const canReorderSets = !query.trim() && policyFilter === "all" && statusFilter === "all";

  const filteredRuleSets = useMemo(() => {
    const q = query.trim().toLowerCase();
    return allRuleSets.filter((item) => {
      if (policyFilter !== "all" && item.policy !== policyFilter) return false;
      if (statusFilter === "enabled" && !item.enabled) return false;
      if (statusFilter === "disabled" && item.enabled) return false;
      if (!q) return true;
      return `${item.name} ${item.url} ${item.policy} ${item.behavior} ${item.format}`.toLowerCase().includes(q);
    });
  }, [allRuleSets, query, policyFilter, statusFilter]);

  const indexById = useMemo(() => {
    const map = new Map();
    allRuleSets.forEach((item, index) => map.set(item.id, index));
    return map;
  }, [allRuleSets]);

  const reorderToIds = (orderedIds, successText) =>
    run(
      () => api.reorderRuleSets(orderedIds),
      successText,
      (cur) => {
        const byId = new Map(cur.ruleSets.map((item) => [item.id, item]));
        return { ...cur, ruleSets: orderedIds.map((id) => byId.get(id)).filter(Boolean) };
      },
    );

  const moveRuleSetToTop = (ruleSetId) => {
    const ids = allRuleSets.map((item) => item.id);
    const idx = ids.indexOf(ruleSetId);
    if (idx <= 0) return;
    const next = [ruleSetId, ...ids.filter((id) => id !== ruleSetId)];
    reorderToIds(next, "规则集已置顶，应用后生效。");
  };

  const handleDropOnRow = (targetId) => {
    if (!canManage || !canReorderSets || !dragId || dragId === targetId) {
      setDragId(null);
      setDragOverId(null);
      return;
    }
    const ids = allRuleSets.map((item) => item.id);
    const from = ids.indexOf(dragId);
    const to = ids.indexOf(targetId);
    setDragId(null);
    setDragOverId(null);
    if (from < 0 || to < 0 || from === to) return;
    const next = [...ids];
    const [moved] = next.splice(from, 1);
    next.splice(to, 0, moved);
    reorderToIds(next, "规则集顺序已更新，应用后生效。");
  };

  const openNewCustomModal = (placement = "before") => {
    setCustomEditor({
      mode: "guided",
      ruleType: "DOMAIN-SUFFIX",
      matcher: "",
      policy: policyOptions[0] || "DIRECT",
      extra: "",
      content: "",
      placement,
      note: "",
      enabled: true,
    });
  };

  const openEditCustomModal = (rule) => {
    const parsed = parseGuidedRule(rule.content);
    setCustomEditor({
      ...rule,
      ...parsed,
      policy: parsed.policy || policyOptions[0] || "DIRECT",
    });
  };

  const saveSet = async (event) => {
    event.preventDefault();
    const { id, providerId, ...payload } = setEditor;
    const ok = await run(
      () => (id ? api.updateRuleSet(id, payload) : api.createRuleSet(payload)),
      id ? "规则集已更新，应用后生效。" : "规则集已添加，应用后生效。",
      (cur) => {
        if (id) {
          return { ...cur, ruleSets: cur.ruleSets.map((r) => (r.id === id ? { ...r, ...payload } : r)) };
        }
        const newId = `demo-${Date.now()}`;
        return { ...cur, ruleSets: [...cur.ruleSets, { id: newId, providerId: newId, ...payload }] };
      },
    );
    if (ok) setSetEditor(null);
  };

  const saveCustom = async (event) => {
    event.preventDefault();
    const content = buildRuleContent(customEditor);
    if (!content || content.split(",").filter(Boolean).length < 2) {
      setMessage("请填写完整的规则匹配值与目标策略。");
      setIsError(true);
      return;
    }
    const payload = {
      content,
      placement: customEditor.placement || "before",
      note: customEditor.note || "",
    };
    const id = customEditor.id;
    const parts = content.split(",").map((p) => p.trim());
    const ok = await run(
      () => (id ? api.updateCustomRule(id, payload) : api.createCustomRule(payload)),
      id ? "自定义规则已更新，应用后生效。" : "自定义规则已添加，应用后生效。",
      (cur) => {
        const parsedFields = { type: parts[0] || "UNKNOWN", matcher: parts[1] || "", policy: parts[2] || "" };
        if (id) {
          return { ...cur, customRules: cur.customRules.map((r) => (r.id === id ? { ...r, ...payload, ...parsedFields } : r)) };
        }
        return {
          ...cur,
          customRules: [...cur.customRules, { id: `cr-${Date.now()}`, enabled: true, ...payload, ...parsedFields }],
        };
      },
    );
    if (ok) setCustomEditor(null);
  };

  const applyChanges = () =>
    run(
      api.applyRules,
      "规则已校验并热重载到网关。",
      (cur) => ({ ...cur, appliedRevision: (cur.revision || 1) + 1 }),
    );

  const renderCustomGroup = (title, subtitle, items, placement) => (
    <section className="panel rules-custom-section">
      <div className="rules-custom-head">
        <div>
          <h3>
            {title}
            <span className="rules-count-badge">{items.length}</span>
          </h3>
          <p>{subtitle}</p>
        </div>
        {canManage && (
          <button type="button" className="filter-button" disabled={busy} onClick={() => openNewCustomModal(placement)}>
            <Plus weight="bold" /> 添加{placement === "before" ? "前置" : "后置"}规则
          </button>
        )}
      </div>
      {items.length ? (
        <div className="rules-custom-list">
          {items.map((rule, idx) => (
            <div className={`rules-custom-row ${!rule.enabled ? "disabled" : ""}`} key={rule.id}>
              <label className="rule-switch" title={rule.enabled ? "已启用" : "已停用"}>
                <input
                  type="checkbox"
                  disabled={!canManage || busy}
                  checked={rule.enabled}
                  onChange={(event) =>
                    run(
                      () => api.updateCustomRule(rule.id, { enabled: event.target.checked }),
                      event.target.checked ? "自定义规则已启用，应用后生效。" : "自定义规则已停用，应用后生效。",
                      (cur) => ({
                        ...cur,
                        customRules: cur.customRules.map((r) => (r.id === rule.id ? { ...r, enabled: event.target.checked } : r)),
                      }),
                    )
                  }
                />
                <i />
              </label>
              <div className="rules-custom-main">
                <div className="rules-custom-expr">
                  <span className="rules-type-tag">{rule.type || "RULE"}</span>
                  <code title={rule.content}>{rule.matcher || rule.content}</code>
                </div>
                {rule.note && <small className="rules-custom-note">{rule.note}</small>}
              </div>
              <span className="policy-chip">{rule.policy || "—"}</span>
              {canManage && (
                <span className="rule-row-actions">
                  <button
                    type="button"
                    disabled={busy || idx === 0}
                    title="上移"
                    aria-label="上移"
                    onClick={() =>
                      run(
                        () => api.moveCustomRule(rule.id, "up"),
                        "自定义规则顺序已更新，应用后生效。",
                        (cur) => {
                          const list = [...cur.customRules];
                          const globalIdx = list.findIndex((r) => r.id === rule.id);
                          const prev = items[idx - 1];
                          const prevIdx = list.findIndex((r) => r.id === prev.id);
                          [list[globalIdx], list[prevIdx]] = [list[prevIdx], list[globalIdx]];
                          return { ...cur, customRules: list };
                        },
                      )
                    }
                  >
                    <ArrowUp />
                  </button>
                  <button
                    type="button"
                    disabled={busy || idx === items.length - 1}
                    title="下移"
                    aria-label="下移"
                    onClick={() =>
                      run(
                        () => api.moveCustomRule(rule.id, "down"),
                        "自定义规则顺序已更新，应用后生效。",
                        (cur) => {
                          const list = [...cur.customRules];
                          const globalIdx = list.findIndex((r) => r.id === rule.id);
                          const next = items[idx + 1];
                          const nextIdx = list.findIndex((r) => r.id === next.id);
                          [list[globalIdx], list[nextIdx]] = [list[nextIdx], list[globalIdx]];
                          return { ...cur, customRules: list };
                        },
                      )
                    }
                  >
                    <ArrowDown />
                  </button>
                  <button type="button" title="编辑" onClick={() => openEditCustomModal(rule)}>
                    <PencilSimple />
                  </button>
                  <button
                    type="button"
                    className="danger-link"
                    title="删除"
                    onClick={() =>
                      confirm("删除这条自定义规则？") &&
                      run(
                        () => api.deleteCustomRule(rule.id),
                        "自定义规则已删除，应用后生效。",
                        (cur) => ({ ...cur, customRules: cur.customRules.filter((r) => r.id !== rule.id) }),
                      )
                    }
                  >
                    <Trash />
                  </button>
                </span>
              )}
            </div>
          ))}
        </div>
      ) : (
        <div className="rules-empty-inline">暂无{placement === "before" ? "前置" : "后置"}自定义规则</div>
      )}
    </section>
  );

  const enabledSetsCount = workspace?.counts?.enabledRuleSets ?? allRuleSets.filter((item) => item.enabled).length;
  const totalSetsCount = workspace?.counts?.ruleSets ?? allRuleSets.length;
  const enabledCustomCount = allCustomRules.filter((item) => item.enabled).length;

  return (
    <div className="page-content rules-page">
      <div className="rules-workspace-head">
        <div className="rules-head-left">
          <h2>规则管理</h2>
          <Tabs value={tab} onValueChange={setTab} variant="segment" className="beui-tabs-host">
            <TabsList>
              <TabsTrigger value="sets" className="px-3.5 py-1.5 text-xs font-semibold whitespace-nowrap">
                规则集 ({totalSetsCount})
              </TabsTrigger>
              <TabsTrigger value="custom" className="px-3.5 py-1.5 text-xs font-semibold whitespace-nowrap">
                自定义规则 ({allCustomRules.length})
              </TabsTrigger>
              <TabsTrigger value="chain" className="px-3.5 py-1.5 text-xs font-semibold whitespace-nowrap">
                匹配链预览
              </TabsTrigger>
            </TabsList>
          </Tabs>
        </div>

        <div className="rules-actions">
          {canManage && tab === "custom" ? (
            <button type="button" className="primary-button" disabled={busy} onClick={() => openNewCustomModal("before")}>
              <Plus weight="bold" /> 添加单条规则
            </button>
          ) : (
            canManage && (
              <button
                type="button"
                className="primary-button"
                disabled={busy}
                onClick={() => setSetEditor({ ...emptyRuleSet, policy: policyOptions[0] || "" })}
              >
                <Plus weight="bold" /> 添加规则集
              </button>
            )
          )}
          {canManage && tab !== "custom" && (
            <button type="button" className="filter-button" disabled={busy} onClick={() => openNewCustomModal("before")}>
              添加单条规则
            </button>
          )}
          {canManage && (
            <button
              type="button"
              className="filter-button"
              disabled={busy || !workspace?.appliedRevision}
              onClick={() =>
                run(
                  () => Promise.all(allRuleSets.filter((item) => item.enabled).map((item) => api.refreshRuleSet(item.id))),
                  "所有已启用规则集均已刷新。",
                )
              }
            >
              <ArrowClockwise className={busy ? "spinning" : ""} /> 刷新规则源
            </button>
          )}
          {canManage && (
            <button type="button" className="filter-button" disabled={syncBusy} onClick={openGithubEditor}>
              <GitBranch /> GitHub 同步
            </button>
          )}
        </div>
      </div>

      {workspace?.dirty && canManage && (
        <div className="rules-dirty-banner" role="status">
          <div className="rules-dirty-copy">
            <WarningCircle weight="fill" />
            <span>
              <strong>有未应用的规则修改</strong>
              <em>
                工作区 r{workspace.revision} · 网关当前运行 r{workspace.appliedRevision || 0}
              </em>
            </span>
          </div>
          <button type="button" className="primary-button" disabled={busy} onClick={applyChanges}>
            {busy ? "应用中…" : "立即应用并热重载"}
          </button>
        </div>
      )}

      {message && (
        <div className={`inline-message ${isError ? "is-error" : ""}`}>
          {isError ? <WarningCircle /> : <CheckCircle />}
          {message}
        </div>
      )}

      <div className="rules-kpi-strip">
        <div>
          <span>已启用规则集</span>
          <strong>
            {enabledSetsCount} <small>/ {totalSetsCount}</small>
          </strong>
        </div>
        <div>
          <span>自定义覆盖</span>
          <strong>
            {enabledCustomCount} <small>/ {allCustomRules.length} · 前置 {beforeRules.length} · 后置 {afterRules.length}</small>
          </strong>
        </div>
        <div>
          <span>工作区状态</span>
          <strong className={workspace?.dirty ? "is-dirty" : "is-synced"}>
            {workspace?.dirty ? `待应用 (r${workspace?.revision})` : `已同步 (r${workspace?.revision ?? "—"})`}
          </strong>
        </div>
        <div>
          <span>安全兜底</span>
          <strong>{workspace?.fallbackRules?.at(-1)?.policy || "—"}</strong>
        </div>
      </div>

      <form className="rules-trace-bar" onSubmit={runTrace}>
        <label className="search-box rules-trace-input">
          <MagnifyingGlass />
          <input
            value={traceTarget}
            onChange={(event) => setTraceTarget(event.target.value)}
            placeholder="输入域名、URL 或 IP 测试实际分流走向（如 chatgpt.com）"
          />
          {traceTarget && (
            <button
              type="button"
              aria-label="清空诊断输入"
              onClick={() => {
                setTraceTarget("");
                setTraceResult(null);
                setTraceError("");
              }}
            >
              <X />
            </button>
          )}
        </label>
        <button type="submit" className="filter-button" disabled={traceBusy || !traceTarget.trim()}>
          {traceBusy ? "诊断中…" : "诊断"}
        </button>
        {traceResult && (
          <div className="rules-trace-result" title={(traceResult.chains || [traceResult.finalOutbound]).filter(Boolean).join(" › ")}>
            <span className="rules-trace-rule">{traceResult.matchedRule || traceResult.policy}</span>
            <span className="rules-trace-sep">·</span>
            <span className="rules-trace-chain">
              {(traceResult.chains && traceResult.chains.length ? traceResult.chains : [traceResult.finalOutbound]).filter(Boolean).join(" › ")}
            </span>
            {traceResult.dnsMode && <em className="rules-trace-dns">{traceResult.dnsMode}</em>}
            <button
              type="button"
              className="rules-trace-clear"
              onClick={() => {
                setTraceResult(null);
                setTraceError("");
              }}
            >
              清除
            </button>
          </div>
        )}
        {traceError && (
          <div className="rules-trace-result is-error">
            <WarningCircle />
            <span>{traceError}</span>
          </div>
        )}
      </form>

      {tab === "sets" && (
        <section className="panel rules-sets-panel">
          <div className="rules-filter-bar">
            <div className="rules-filter-top">
              <label className="search-box">
                <MagnifyingGlass />
                <input
                  value={query}
                  onChange={(event) => setQuery(event.target.value)}
                  placeholder="搜索规则集名称、来源域名或目标策略…"
                />
                {query && (
                  <button type="button" aria-label="清除搜索" onClick={() => setQuery("")}>
                    <X />
                  </button>
                )}
              </label>
              <div className="rules-status-pills" role="group" aria-label="状态筛选">
                {[
                  ["all", "全部"],
                  ["enabled", "已启用"],
                  ["disabled", "已停用"],
                ].map(([val, label]) => (
                  <button
                    key={val}
                    type="button"
                    className={statusFilter === val ? "active" : ""}
                    onClick={() => setStatusFilter(val)}
                  >
                    {label}
                  </button>
                ))}
              </div>
            </div>

            {policyPills.length > 1 && (
              <div className="rules-policy-pills" role="group" aria-label="按目标策略筛选">
                <button
                  type="button"
                  className={policyFilter === "all" ? "active" : ""}
                  onClick={() => setPolicyFilter("all")}
                >
                  全部策略 <em>{allRuleSets.length}</em>
                </button>
                {policyPills.map(([policy, count]) => (
                  <button
                    key={policy}
                    type="button"
                    className={policyFilter === policy ? "active" : ""}
                    onClick={() => setPolicyFilter((current) => (current === policy ? "all" : policy))}
                  >
                    {policy} <em>{count}</em>
                  </button>
                ))}
              </div>
            )}
          </div>

          <div className="rules-table-head">
            <span>优先级</span>
            <span>规则集与来源</span>
            <span>目标策略（可直接切换）</span>
            <span>周期</span>
            <span>操作</span>
          </div>

          {filteredRuleSets.length ? (
            <div className="rules-table-body">
              {filteredRuleSets.map((item) => {
                const index = indexById.get(item.id) ?? 0;
                const isDragging = dragId === item.id;
                const isDragOver = dragOverId === item.id && dragId !== item.id;
                return (
                  <div
                    key={item.id}
                    className={`rules-table-row ${!item.enabled ? "disabled" : ""} ${isDragging ? "is-dragging" : ""} ${isDragOver ? "is-drag-over" : ""}`}
                    draggable={Boolean(canManage && canReorderSets && !busy)}
                    onDragStart={(event) => {
                      setDragId(item.id);
                      event.dataTransfer.effectAllowed = "move";
                      event.dataTransfer.setData("text/plain", item.id);
                    }}
                    onDragOver={(event) => {
                      if (!canReorderSets || !dragId) return;
                      event.preventDefault();
                      if (dragOverId !== item.id) setDragOverId(item.id);
                    }}
                    onDragLeave={() => {
                      if (dragOverId === item.id) setDragOverId(null);
                    }}
                    onDrop={(event) => {
                      event.preventDefault();
                      handleDropOnRow(item.id);
                    }}
                    onDragEnd={() => {
                      setDragId(null);
                      setDragOverId(null);
                    }}
                  >
                    <span className="rules-priority-cell">
                      {canManage && (
                        <span
                          className={`rules-drag-handle ${canReorderSets ? "" : "is-disabled"}`}
                          title={canReorderSets ? "拖拽调整匹配优先级" : "清除筛选后可拖拽排序"}
                        >
                          <DotsSixVertical weight="bold" />
                        </span>
                      )}
                      <b className="rules-index-num">{String(index + 1).padStart(2, "0")}</b>
                      <label className="rule-switch" title={item.enabled ? "已启用" : "已停用"}>
                        <input
                          type="checkbox"
                          disabled={!canManage || busy}
                          checked={item.enabled}
                          onChange={(event) =>
                            run(
                              () => api.updateRuleSet(item.id, { enabled: event.target.checked }),
                              event.target.checked ? "规则集已启用，应用后生效。" : "规则集已停用，应用后生效。",
                              (cur) => ({
                                ...cur,
                                ruleSets: cur.ruleSets.map((r) =>
                                  r.id === item.id ? { ...r, enabled: event.target.checked } : r,
                                ),
                              }),
                            )
                          }
                        />
                        <i />
                      </label>
                    </span>

                    <span className="rules-name-cell">
                      <strong>{item.name}</strong>
                      <small>
                        <span className="rules-meta-pill">
                          {item.behavior}/{item.format}
                        </span>
                        <span className="rules-host-text" title={item.url}>
                          {sourceHost(item.url)}
                        </span>
                      </small>
                    </span>

                    <span className="rules-policy-cell">
                      {canManage ? (
                        <select
                          aria-label={`${item.name} 目标策略`}
                          className="rules-inline-policy"
                          disabled={busy}
                          value={item.policy}
                          onChange={(event) => {
                            const nextPolicy = event.target.value;
                            run(
                              () => api.updateRuleSet(item.id, { policy: nextPolicy }),
                              `已将「${item.name}」指向 ${nextPolicy}，应用后生效。`,
                              (cur) => ({
                                ...cur,
                                ruleSets: cur.ruleSets.map((r) => (r.id === item.id ? { ...r, policy: nextPolicy } : r)),
                              }),
                            );
                          }}
                        >
                          {policyOptions.map((policy) => (
                            <option key={policy} value={policy}>
                              {policy}
                            </option>
                          ))}
                        </select>
                      ) : (
                        <b className="policy-chip">{item.policy}</b>
                      )}
                    </span>

                    <span className="rule-interval">{Math.round((item.interval || 86400) / 3600)}h</span>

                    <span className="rule-row-actions">
                      {canManage && (
                        <>
                          <button
                            type="button"
                            disabled={busy || index === 0 || !canReorderSets}
                            title="移到顶部"
                            aria-label="移到顶部"
                            onClick={() => moveRuleSetToTop(item.id)}
                          >
                            <ArrowLineUp />
                          </button>
                          <button
                            type="button"
                            disabled={busy || index === 0 || !canReorderSets}
                            title="上移"
                            aria-label="上移"
                            onClick={() =>
                              run(
                                () => api.moveRuleSet(item.id, "up"),
                                "顺序已调整，应用后生效。",
                                (cur) => {
                                  const list = [...cur.ruleSets];
                                  [list[index - 1], list[index]] = [list[index], list[index - 1]];
                                  return { ...cur, ruleSets: list };
                                },
                              )
                            }
                          >
                            <ArrowUp />
                          </button>
                          <button
                            type="button"
                            disabled={busy || index === allRuleSets.length - 1 || !canReorderSets}
                            title="下移"
                            aria-label="下移"
                            onClick={() =>
                              run(
                                () => api.moveRuleSet(item.id, "down"),
                                "顺序已调整，应用后生效。",
                                (cur) => {
                                  const list = [...cur.ruleSets];
                                  [list[index], list[index + 1]] = [list[index + 1], list[index]];
                                  return { ...cur, ruleSets: list };
                                },
                              )
                            }
                          >
                            <ArrowDown />
                          </button>
                          <button
                            type="button"
                            disabled={busy}
                            title="编辑规则集"
                            onClick={() => setSetEditor({ ...item })}
                          >
                            <PencilSimple />
                          </button>
                          <button
                            type="button"
                            className="danger-link"
                            disabled={busy}
                            title="删除规则集"
                            onClick={() =>
                              confirm(`删除规则集「${item.name}」？`) &&
                              run(
                                () => api.deleteRuleSet(item.id),
                                "规则集已删除，应用后生效。",
                                (cur) => ({ ...cur, ruleSets: cur.ruleSets.filter((r) => r.id !== item.id) }),
                              )
                            }
                          >
                            <Trash />
                          </button>
                        </>
                      )}
                    </span>
                  </div>
                );
              })}
            </div>
          ) : (
            <div className="rules-empty-state">
              <SlidersHorizontal />
              <strong>没有匹配的规则集</strong>
              <button
                type="button"
                className="filter-button"
                onClick={() => {
                  setQuery("");
                  setPolicyFilter("all");
                  setStatusFilter("all");
                }}
              >
                重置筛选条件
              </button>
            </div>
          )}
        </section>
      )}

      {tab === "custom" && (
        <div className="rules-custom-grid">
          {renderCustomGroup("前置覆盖规则", "优先于所有内置与第三方规则集匹配，适合强制直连或定点分流。", beforeRules, "before")}
          {renderCustomGroup("后置覆盖规则", "在所有规则集之后、国内 IP 与最终兜底规则之前生效。", afterRules, "after")}
        </div>
      )}

      {tab === "chain" && (
        <section className="panel rules-chain-panel">
          <div className="rules-chain-head">
            <div>
              <h3>生效匹配顺序预览</h3>
              <p>Mihomo 按自上而下的顺序逐条匹配请求，命中第一条后即刻执行目标策略。</p>
            </div>
            <span className="rules-chain-total">
              共 {beforeRules.filter((r) => r.enabled).length + enabledSetsCount + afterRules.filter((r) => r.enabled).length + (workspace?.fallbackRules?.length || 0)} 条生效项
            </span>
          </div>

          <div className="rules-pipeline">
            <div className="rules-stage">
              <div className="rules-stage-badge is-primary">1</div>
              <div className="rules-stage-body">
                <h4>前置自定义规则（{beforeRules.filter((r) => r.enabled).length} 条生效）</h4>
                {beforeRules.filter((r) => r.enabled).length ? (
                  <div className="rules-stage-chips">
                    {beforeRules
                      .filter((r) => r.enabled)
                      .map((r) => (
                        <span key={r.id} className="rules-stage-chip">
                          <code>{r.content}</code>
                        </span>
                      ))}
                  </div>
                ) : (
                  <p className="rules-stage-empty">无启用项</p>
                )}
              </div>
            </div>

            <div className="rules-stage">
              <div className="rules-stage-badge is-info">2</div>
              <div className="rules-stage-body">
                <h4>有序规则集（{enabledSetsCount} / {totalSetsCount} 个生效）</h4>
                <div className="rules-stage-chips">
                  {allRuleSets
                    .filter((item) => item.enabled)
                    .map((item, idx) => (
                      <span key={item.id} className="rules-stage-chip">
                        <b>{String(idx + 1).padStart(2, "0")}</b>
                        <span>{item.name}</span>
                        <em>→ {item.policy}</em>
                      </span>
                    ))}
                </div>
              </div>
            </div>

            <div className="rules-stage">
              <div className="rules-stage-badge is-warn">3</div>
              <div className="rules-stage-body">
                <h4>后置自定义规则（{afterRules.filter((r) => r.enabled).length} 条生效）</h4>
                {afterRules.filter((r) => r.enabled).length ? (
                  <div className="rules-stage-chips">
                    {afterRules
                      .filter((r) => r.enabled)
                      .map((r) => (
                        <span key={r.id} className="rules-stage-chip">
                          <code>{r.content}</code>
                        </span>
                      ))}
                  </div>
                ) : (
                  <p className="rules-stage-empty">无启用项</p>
                )}
              </div>
            </div>

            <div className="rules-stage">
              <div className="rules-stage-badge is-safe">4</div>
              <div className="rules-stage-body">
                <h4>
                  <ShieldCheck weight="fill" /> 安全兜底规则（始终生效）
                </h4>
                <div className="rules-stage-chips">
                  {(workspace?.fallbackRules || []).map((rule, idx) => (
                    <span key={idx} className="rules-stage-chip">
                      <code>{rule.content}</code>
                    </span>
                  ))}
                </div>
              </div>
            </div>
          </div>
        </section>
      )}

      {setEditor && (
        <div className="modal-backdrop" onMouseDown={() => setSetEditor(null)}>
          <form
            className="user-modal rule-modal"
            role="dialog"
            aria-modal="true"
            aria-labelledby="rule-set-editor-title"
            onMouseDown={(event) => event.stopPropagation()}
            onSubmit={saveSet}
          >
            <div className="modal-heading">
              <div>
                <span className="eyebrow">规则集</span>
                <h3 id="rule-set-editor-title">{setEditor.id ? "编辑规则集" : "添加规则集"}</h3>
              </div>
              <button type="button" aria-label="关闭规则集编辑器" onClick={() => setSetEditor(null)}>
                <X />
              </button>
            </div>
            <label>
              名称
              <input
                required
                autoFocus
                value={setEditor.name}
                onChange={(event) => setSetEditor({ ...setEditor, name: event.target.value })}
              />
            </label>
            <label>
              远程地址
              <input
                required
                type="url"
                value={setEditor.url}
                onChange={(event) => setSetEditor({ ...setEditor, url: event.target.value })}
              />
            </label>
            <label>
              目标策略
              <select
                value={setEditor.policy}
                onChange={(event) => setSetEditor({ ...setEditor, policy: event.target.value })}
              >
                {policyOptions.map((policy) => (
                  <option key={policy} value={policy}>
                    {policy}
                  </option>
                ))}
              </select>
            </label>
            <div className="modal-fields">
              <label>
                更新周期（秒）
                <input
                  type="number"
                  min="300"
                  value={setEditor.interval}
                  onChange={(event) => setSetEditor({ ...setEditor, interval: Number(event.target.value) })}
                />
              </label>
              <label>
                行为类型
                <select
                  value={setEditor.behavior || "classical"}
                  onChange={(event) => setSetEditor({ ...setEditor, behavior: event.target.value })}
                >
                  <option value="classical">classical</option>
                  <option value="domain">domain</option>
                  <option value="ipcidr">ipcidr</option>
                </select>
              </label>
            </div>
            <label>
              内容格式
              <select
                value={setEditor.format}
                onChange={(event) => setSetEditor({ ...setEditor, format: event.target.value })}
              >
                <option value="text">text</option>
                <option value="yaml">yaml</option>
                <option value="mrs">mrs（仅 domain / ipcidr）</option>
              </select>
            </label>
            <button className="primary-button modal-submit" disabled={busy}>
              保存到工作区
            </button>
          </form>
        </div>
      )}

      {customEditor && (
        <div className="modal-backdrop" onMouseDown={() => setCustomEditor(null)}>
          <form
            className="user-modal rule-modal"
            role="dialog"
            aria-modal="true"
            aria-labelledby="custom-rule-editor-title"
            onMouseDown={(event) => event.stopPropagation()}
            onSubmit={saveCustom}
          >
            <div className="modal-heading">
              <div>
                <span className="eyebrow">自定义规则</span>
                <h3 id="custom-rule-editor-title">{customEditor.id ? "编辑自定义规则" : "添加自定义规则"}</h3>
              </div>
              <button type="button" aria-label="关闭自定义规则编辑器" onClick={() => setCustomEditor(null)}>
                <X />
              </button>
            </div>

            <div className="ai-provider-picker">
              <button
                type="button"
                className={customEditor.mode === "guided" ? "active" : ""}
                onClick={() => setCustomEditor({ ...customEditor, mode: "guided" })}
              >
                表单向导
              </button>
              <button
                type="button"
                className={customEditor.mode === "raw" ? "active" : ""}
                onClick={() =>
                  setCustomEditor({
                    ...customEditor,
                    mode: "raw",
                    content: customEditor.content || buildRuleContent(customEditor),
                  })
                }
              >
                原始语法
              </button>
            </div>

            {customEditor.mode === "guided" ? (
              <>
                <div className="modal-fields">
                  <label>
                    匹配类型
                    <select
                      value={customEditor.ruleType}
                      onChange={(event) => setCustomEditor({ ...customEditor, ruleType: event.target.value })}
                    >
                      {GUIDED_RULE_TYPES.map((item) => (
                        <option key={item.value} value={item.value}>
                          {item.label}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label>
                    目标策略
                    <select
                      value={customEditor.policy}
                      onChange={(event) => setCustomEditor({ ...customEditor, policy: event.target.value })}
                    >
                      {policyOptions.map((policy) => (
                        <option key={policy} value={policy}>
                          {policy}
                        </option>
                      ))}
                    </select>
                  </label>
                </div>
                <label>
                  匹配目标
                  <input
                    required
                    autoFocus
                    value={customEditor.matcher}
                    onChange={(event) => setCustomEditor({ ...customEditor, matcher: event.target.value })}
                    placeholder={
                      GUIDED_RULE_TYPES.find((item) => item.value === customEditor.ruleType)?.placeholder || "example.com"
                    }
                  />
                </label>
                <div className="rules-preview-box">
                  <span>生成规则</span>
                  <code>{buildRuleContent(customEditor) || "—"}</code>
                </div>
              </>
            ) : (
              <label>
                规则内容
                <input
                  required
                  autoFocus
                  value={customEditor.content}
                  onChange={(event) => setCustomEditor({ ...customEditor, content: event.target.value })}
                  placeholder="DOMAIN-SUFFIX,example.com,DIRECT"
                />
                <small>使用 Mihomo 规则语法；保存后会解析并在应用时校验策略引用。</small>
              </label>
            )}

            <div className="modal-fields">
              <label>
                生效位置
                <select
                  value={customEditor.placement}
                  onChange={(event) => setCustomEditor({ ...customEditor, placement: event.target.value })}
                >
                  <option value="before">前置（优先于所有规则集）</option>
                  <option value="after">后置（规则集之后、兜底之前）</option>
                </select>
              </label>
              <label>
                备注
                <input
                  value={customEditor.note || ""}
                  onChange={(event) => setCustomEditor({ ...customEditor, note: event.target.value })}
                  placeholder="可选说明"
                />
              </label>
            </div>

            <button className="primary-button modal-submit" disabled={busy}>
              保存到工作区
            </button>
          </form>
        </div>
      )}

      {githubEditor && (
        <div className="modal-backdrop" onMouseDown={() => setGithubEditor(null)}>
          <form
            className="user-modal rule-modal"
            role="dialog"
            aria-modal="true"
            aria-labelledby="github-editor-title"
            onMouseDown={(event) => event.stopPropagation()}
            onSubmit={saveGithubConfig}
          >
            <div className="modal-heading">
              <div>
                <span className="eyebrow">自定义规则</span>
                <h3 id="github-editor-title">GitHub 同步</h3>
              </div>
              <button type="button" aria-label="关闭 GitHub 同步" onClick={() => setGithubEditor(null)}>
                <X />
              </button>
            </div>
            <label>
              仓库
              <input
                autoFocus
                value={githubEditor.repo}
                onChange={(event) => setGithubEditor({ ...githubEditor, repo: event.target.value })}
                placeholder="例如 owner/repo"
                required
              />
            </label>
            <label>
              分支
              <input
                value={githubEditor.branch}
                onChange={(event) => setGithubEditor({ ...githubEditor, branch: event.target.value })}
                placeholder="留空使用仓库默认分支"
              />
            </label>
            <label>
              文件路径
              <input
                value={githubEditor.path}
                onChange={(event) => setGithubEditor({ ...githubEditor, path: event.target.value })}
                placeholder="例如 Clash/egresscope-custom-rules.json"
                required
              />
            </label>
            <label>
              Personal Access Token
              <input
                type="password"
                autoComplete="new-password"
                value={githubEditor.token || ""}
                onChange={(event) => setGithubEditor({ ...githubEditor, token: event.target.value })}
                placeholder={githubEditor.tokenConfigured ? "已配置；留空表示保留" : "需要 repo 写权限的 Token"}
              />
            </label>
            {github?.lastError && (
              <div className="subscription-error">
                <WarningCircle />
                {github.lastError}
              </div>
            )}
            <div className="modal-actions-row">
              <button type="submit" className="primary-button modal-submit" disabled={syncBusy}>
                {syncBusy ? "处理中…" : "保存配置"}
              </button>
              <button
                type="button"
                className="filter-button"
                disabled={syncBusy || !github?.tokenConfigured}
                onClick={() => runGithubSync("pull", "拉取会用 GitHub 上的规则替换本地自定义规则，继续吗？")}
              >
                从 GitHub 拉取
              </button>
              <button
                type="button"
                className="filter-button"
                disabled={syncBusy || !github?.tokenConfigured}
                onClick={() => runGithubSync("push")}
              >
                推送到 GitHub
              </button>
            </div>
            <div className="github-sync-status">
              {github?.lastSyncAt ? `上次同步 ${shanghaiTime(github.lastSyncAt)}` : "尚未同步"}
            </div>
          </form>
        </div>
      )}
    </div>
  );
}
