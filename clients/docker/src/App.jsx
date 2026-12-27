import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import {
  ArrowClockwise,
  ArrowDown,
  ArrowsDownUp,
  ArrowUp,
  CaretDown,
  CheckCircle,
  CircleNotch,
  CloudArrowDown,
  Copy,
  DotsThreeVertical,
  DownloadSimple,
  FileCode,
  Funnel,
  HardDrives,
  LinkSimple,
  Lightning,
  MagnifyingGlass,
  PencilSimple,
  Plus,
  Pulse,
  ShieldCheck,
  Stack,
  Trash,
  WarningCircle,
  WifiHigh,
  X,
  XCircle,
  AppleLogo,
} from "@phosphor-icons/react";
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  Cell,
  Legend,
  Line,
  LineChart,
  Pie,
  PieChart,
  ResponsiveContainer,
  Sankey,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import { api, subscribeLive } from "./api";
import { ProxyAccessPanel } from "./features/gateway/ProxyAccessPanel";
import { AgentAccessPanel } from "./features/gateway/AgentAccessPanel";
import { GatewayRuntimePanel } from "./features/gateway/GatewayRuntimePanel";
import { RulesPage } from "./features/rules/RulesPage";
import { canOpenPage, PAGE_TITLES, pageDefinition } from "./app/page-map";
import { PageRenderer } from "./app/PageRenderer";
import { LoginScreen, ServiceUnavailable } from "./components/AuthScreens";
import { Sidebar, Topbar } from "./components/AppShell";
import { toast } from "@/components/motion/animated-toast-stack";
import { StatefulButton } from "@/components/motion/button/stateful";
import { RefreshButton } from "@/components/motion/refresh-button";
import { Tabs, TabsList, TabsTrigger } from "@/components/motion/tabs";
import { AppCommandPalette } from "./components/AppCommandPalette";
import { demoDashboard, demoDevice, demoStrategies } from "./demo-data";
import { ConnectionsPage } from "./features/observability/ConnectionsPage";
import { Dashboard } from "./features/observability/DashboardPage";
import { DeviceFlow } from "./features/observability/DeviceAnalysisPage";
import { AuditPage } from "./features/observability/TrafficAnalysisPage";
import { UsersPage } from "./features/users/UsersPage";
import { ChangePasswordDialog } from "./features/users/PasswordDialog";
import { bytes, connectionDuration, connectionTime, rate } from "./lib/formatters";

const DEMO_MODE = import.meta.env.DEV || import.meta.env.VITE_DEMO_MODE === "true";

function StrategiesPage({ strategies, onChanged, canManage }) {
  const [view, setView] = useState(() => new URLSearchParams(location.search).get("tab") === "smart" ? "smart" : "groups");
  const [smartData, setSmartData] = useState(null);
  const [smartLoading, setSmartLoading] = useState(false);
  const [smartGroup, setSmartGroup] = useState("");
  const [expanded, setExpanded] = useState(() => {
    const section = new URLSearchParams(location.search).get("section");
    if (section === "secondary") {
      const first = (strategies.secondary || []).find(group => group.selectable);
      return first ? new Set([first.id]) : new Set();
    }
    return new Set((strategies.primary || []).slice(0, 1).map(group => group.id));
  });
  const [secondaryExpanded, setSecondaryExpanded] = useState(() => new URLSearchParams(location.search).get("section") === "secondary");
  const [query, setQuery] = useState("");
  const [message, setMessage] = useState("");
  const [reconnect, setReconnect] = useState(true);
  const [testState, setTestState] = useState("idle");
  const testTimerRef = useRef(null);
  const [pending, setPending] = useState({});
  useEffect(() => () => clearTimeout(testTimerRef.current), []);

  const loadSmart = async (silent = false) => {
    if (!silent) setSmartLoading(true);
    try {
      const payload = await api.smart();
      setSmartData(payload);
      if (payload?.groups?.length) {
        setSmartGroup(current => payload.groups.some(g => g.name === current) ? current : payload.groups[0].name);
      }
    } catch (error) {
      if (!silent) setMessage(error.message);
    } finally {
      if (!silent) setSmartLoading(false);
    }
  };
  useEffect(() => {
    if (view !== "smart") return undefined;
    loadSmart(false);
    const timer = setInterval(() => loadSmart(true), 5000);
    return () => clearInterval(timer);
  }, [view]);

  const resetSmart = async (groupName = "") => {
    const label = groupName ? `「${groupName}」` : "全部策略组";
    if (!window.confirm(`重置${label}的在线学习与影子对照计数？`)) return;
    setSmartLoading(true);
    try {
      await api.smartReset(groupName);
      await loadSmart(true);
      const copy = `已重置${label}的智能选路学习数据。`;
      setMessage(copy);
      toast.success(copy);
    } catch (error) {
      setMessage(error.message);
      toast.error(error.message || "重置失败");
    } finally {
      setSmartLoading(false);
    }
  };
  const runTestDelay = async () => {
    clearTimeout(testTimerRef.current);
    setTestState("loading");
    setMessage("正在重新测速…");
    try {
      const result = await api.testStrategyDelays();
      const summary = `重新测速完成：${result.updated ?? result.tested ?? 0} 个策略组已更新（${result.elapsedMs} ms）`;
      setMessage(summary);
      toast.success(summary);
      setTestState("success");
      await onChanged(result.strategies);
    } catch (error) {
      setMessage(error.message);
      toast.error(error.message || "测速失败");
      setTestState("error");
    } finally {
      testTimerRef.current = setTimeout(() => setTestState("idle"), 2200);
    }
  };
  const select = async (group, name) => {
    setPending(current => ({ ...current, [group.id]: name }));
    setMessage(`正在切换 ${group.name}…`);
    try {
      const result = await api.selectStrategy(group.id, name, reconnect);
      const reconnectCopy = reconnect
        ? result.snapshotAvailable === false ? "策略已生效，但未能读取待重连会话。" : result.affectedConnections ? `已终止 ${result.closedConnections} 条受影响连接，应用会自动重连。` : "当前没有使用该策略的活跃连接。"
        : "现有连接保持不变，新连接会使用该策略。";
      setMessage(`${group.name} 已切换（${result.elapsedMs} ms）。${reconnectCopy}`);
      toast.success(`${group.name} 已切换`, { description: reconnectCopy });
      await onChanged();
    } catch (error) {
      setMessage(error.message);
      toast.error(error.message || "切换策略失败");
    }
    finally { setPending(current => { const next = { ...current }; delete next[group.id]; return next; }); }
  };
  const delayChip = (item) => <span className={`latency-chip ${item.delayLevel || "unavailable"}`}><i />{item.delay || "待测速"}</span>;
  const regionNodes = (group) => {
    // 只有父组当前出口对应的子组（如 美国 → 美国智能）里选中的节点才是真正的当前出口；
    // 其余子组（最佳/均衡）各自的 now 只是组内状态，不代表流量实际走的节点，不标 selected。
    const activeChildId = group.now;
    const unique = new Map();
    group.children?.forEach(child => {
      const isActive = child.id === activeChildId;
      child.members?.forEach(member => {
        const existing = unique.get(member.id);
        const selected = isActive && member.selected;
        unique.set(member.id, existing ? { ...existing, ...member, selected: existing.selected || selected } : { ...member, selected });
      });
    });
    return [...unique.values()];
  };
  const toggle = (id) => setExpanded(current => {
    if (current.has(id)) return new Set();
    return new Set([id]);
  });
  const memberKind = (group, member) => group.children?.find(child => child.id === member.id)?.modeLabel || (member.id === "DIRECT" ? "直连" : "节点");
  const memberDelay = (group, member) => group.children?.find(child => child.id === member.id) || member;
  const memberCard = (group, member) => {
    const chosen = (pending[group.id] ?? group.nowId) === member.id;
    const automatic = group.children?.find(child => child.id === member.id);
    const disabled = !group.selectable || !canManage || Boolean(pending[group.id]);
    return <button
      type="button"
      className={`proxy-node-card ${chosen ? "selected" : ""} ${automatic ? "automatic" : ""}`}
      key={member.id}
      disabled={disabled}
      onClick={() => select(group, member.id)}
      title={disabled && !canManage ? "当前账户只有查看权限" : `切换到 ${member.name}`}
    >
      <span className="proxy-node-top"><strong>{member.name}</strong>{automatic?.type === "Smart" && <em className="smart-inline-pill">智能</em>}{chosen && <CheckCircle weight="fill" />}</span>
      <span className="proxy-node-meta">{delayChip(memberDelay(group, member))}</span>
      {automatic && <span className="proxy-node-foot"><span>{automatic.type === "LoadBalance" ? `${automatic.health?.available || 0}/${automatic.health?.total || 0} 可用` : automatic.now}</span></span>}
    </button>;
  };
  const strategySection = (group) => {
    const nodes = regionNodes(group);
    const open = expanded.has(group.id) || Boolean(query);
    const members = (group.members || []).filter(member => !query || `${member.name} ${group.name}`.toLowerCase().includes(query.toLowerCase()));
    if (query && !members.length && !nodes.some(node => node.name.toLowerCase().includes(query.toLowerCase()))) return null;
    return <section className={`proxy-group panel ${open ? "is-open" : ""}`} key={group.id}>
      <button className="proxy-group-head" onClick={() => toggle(group.id)} type="button">
        <span className="proxy-group-icon"><ArrowsDownUp weight="bold" /></span>
        <span className="proxy-group-title"><span><b>{group.name}</b><em>{group.typeLabel}</em><small>{group.members?.length || 0}</small></span><span>当前出口 <strong>{pending[group.id] ? `正在切换至 ${pending[group.id]}` : group.now}</strong></span></span>
        <span className="proxy-group-health"><small>{group.health?.available ?? group.members?.length ?? 0}/{group.health?.total ?? group.members?.length ?? 0} 可用</small>{delayChip(group)}</span>
        <CaretDown className={open ? "rotated" : ""} />
      </button>
      {open && <div className="proxy-group-body">
        <div className="proxy-member-grid">{members.map(member => memberCard(group, member))}</div>
        {nodes.length > 0 && <div className="proxy-health-block">
          <div className="proxy-health-title"><span><WifiHigh /> 节点健康</span><small>{nodes.filter(node => node.alive).length}/{nodes.length} 在线</small></div>
          <div className="proxy-health-grid">{nodes.filter(node => !query || node.name.toLowerCase().includes(query.toLowerCase())).map(node => <div className={`proxy-health-node ${node.selected ? "selected" : ""} ${node.alive === false ? "offline" : ""}`} key={node.id}><span className="node-status" /><span><strong title={node.name}>{node.name}</strong></span>{delayChip(node)}</div>)}</div>
        </div>}
      </div>}
    </section>;
  };
  const activeSmart = (smartData?.groups || []).find(g => g.name === smartGroup) || (smartData?.groups || [])[0] || null;
  const globalEval = smartData?.evaluation || {};
  const fmtMs = (val) => (val && val > 0 ? `${Number(val).toFixed(0)} ms` : "—");
  const fmtPct = (val, hasSamples = true) => (hasSamples && val != null ? `${Number(val).toFixed(1)}%` : "—");
  const fmtSaved = (val, hasSamples = true) => {
    if (!hasSamples || val == null) return "—";
    const n = Number(val);
    return `${n >= 0 ? "+" : ""}${n.toFixed(1)} ms`;
  };
  const fmtFailures = (val, hasSamples = true) => {
    if (!hasSamples || val == null) return "—";
    const n = Number(val);
    return `${n >= 0 ? "+" : ""}${n.toFixed(1)} 次`;
  };
  const hasEval = Number(globalEval.samples || 0) > 0;
  const hasUrlEval = hasEval && (globalEval.urlTestEvalSamples == null ? true : Number(globalEval.urlTestEvalSamples) > 0);
  const hasHashEval = hasEval && (globalEval.hashEvalSamples == null ? true : Number(globalEval.hashEvalSamples) > 0);
  return (
    <div className="page-content strategies-page">
      <div className="proxy-workbench-head">
        <div className="strategies-head-left">
          <h2>分流策略</h2>
          <Tabs value={view} onValueChange={setView} variant="segment" className="beui-tabs-host">
            <TabsList>
              <TabsTrigger value="groups" className="px-3.5 py-1.5 text-xs font-semibold whitespace-nowrap">策略切换</TabsTrigger>
              <TabsTrigger value="smart" className="px-3.5 py-1.5 text-xs font-semibold whitespace-nowrap">智能选路 & 效果对照</TabsTrigger>
            </TabsList>
          </Tabs>
        </div>
        {view === "groups" ? (
          <div className="proxy-workbench-actions"><label className="proxy-search"><MagnifyingGlass /><input value={query} onChange={event => setQuery(event.target.value)} placeholder="搜索策略或节点" /></label>{canManage && <StatefulButton type="button" variant="secondary" size="md" state={testState} loadingText="测速中…" successText="测速完成" errorText="测速失败" onClick={runTestDelay} className="h-11 shrink-0 rounded-xl border border-border px-4 text-sm font-semibold">重新测速</StatefulButton>}{canManage && <label className="reconnect-toggle"><input type="checkbox" checked={reconnect} onChange={event => setReconnect(event.target.checked)} /><span><strong>切换后重连</strong></span></label>}</div>
        ) : (
          <div className="proxy-workbench-actions smart-workbench-actions">
            <button type="button" className="filter-button" disabled={smartLoading} onClick={() => loadSmart(false)}><ArrowClockwise className={smartLoading ? "spinning" : ""} /> 刷新</button>
            <a className="filter-button" href={api.smartTelemetryUrl("jsonl")} download="egresscope-smart-telemetry.jsonl"><DownloadSimple /> 导出脱敏 JSONL</a>
            {canManage && <button type="button" className="filter-button is-danger" disabled={smartLoading || !smartData?.available} onClick={() => resetSmart("")}>重置学习</button>}
          </div>
        )}
      </div>
      {message && <div className="inline-message strategy-message">{message}</div>}
      {view === "groups" ? (
      <div className="proxy-groups">{strategies.primary.map(strategySection)}
      <button className="collapsed-groups proxy-secondary-toggle" onClick={() => setSecondaryExpanded(!secondaryExpanded)}><span><Stack />其他规则策略</span><small>{strategies.secondaryCount} 个</small><CaretDown className={secondaryExpanded ? "rotated" : ""}/></button>
      {secondaryExpanded && <div className="secondary-grid">{strategies.secondary.filter(group => !query || `${group.name} ${group.now}`.toLowerCase().includes(query.toLowerCase())).map(group => group.selectable ? (
        <section className={`secondary-group-card ${expanded.has(group.id) ? "is-open" : ""}`} key={group.id}>
          <button className="secondary-group-head" type="button" onClick={() => toggle(group.id)}>
            <span className="secondary-group-name"><b>{group.name}</b><em>{group.typeLabel}</em></span>
            <span className="secondary-group-state"><small>{group.health?.available ?? group.members?.length ?? 0}/{group.health?.total ?? group.members?.length ?? 0} 可用</small><strong>{pending[group.id] ? `正在切换至 ${pending[group.id]}` : group.now}</strong>{delayChip(group)}<CaretDown className={expanded.has(group.id) ? "rotated" : ""} /></span>
          </button>
          {(expanded.has(group.id) || Boolean(query)) && <div className="proxy-member-grid">{group.members.filter(member => !query || `${member.name} ${group.name}`.toLowerCase().includes(query.toLowerCase())).map(member => memberCard(group, member))}</div>}
        </section>
      ) : (
        <div className="secondary-group" key={group.id}><span>{group.name}<em>{group.modeLabel}</em></span><strong>{group.now}</strong><small>{group.health?.available ?? 0}/{group.health?.total ?? 0} 可用</small>{delayChip(group)}</div>
      ))}</div>}</div>
      ) : (
      <div className="smart-eval-workspace">
        {smartData && smartData.available === false ? (
          <section className="panel smart-offline-panel">
            <WarningCircle weight="fill" />
            <div>
              <h3>智能选路内核未就绪</h3>
              <p>{smartData.error || "当前内核未启用 Egresscope Smart 侧车接口（127.0.0.1:9091）。"}</p>
            </div>
          </section>
        ) : (
          <>
            <div className="smart-kpi-grid">
              <div className="panel smart-kpi-card"><span>选路算法</span><strong>{smartData?.algorithm || "contextual-bandit-v1"}</strong><small>{smartData?.groups?.length ?? 0} 个智能组 · {smartData?.trackedSites ?? 0} 站点记忆</small></div>
              <div className="panel smart-kpi-card"><span>累计决策 / 样本</span><strong>{smartData?.totalDecisions ?? 0}</strong><small>有效观测 {globalEval.samples ?? 0} · 遥测缓存 {smartData?.telemetryCount ?? 0}</small></div>
              <div className="panel smart-kpi-card"><span>实测成功率</span><strong className="is-good">{fmtPct(globalEval.smartSuccessRate, hasEval)}</strong><small>故障自动挽救 {globalEval.failoversRescued ?? 0} 次（总切换 {smartData?.totalFailovers ?? 0}）</small></div>
              <div className="panel smart-kpi-card"><span>实测 TTFB</span><strong>{fmtMs(globalEval.smartAvgTtfbMs)}</strong><small>P50 {fmtMs(globalEval.smartP50TtfbMs)} · P95 {fmtMs(globalEval.smartP95TtfbMs)}</small></div>
            </div>

            <section className="panel smart-compare-panel">
              <div className="smart-section-head">
                <div>
                  <h3>影子基线效果对照（100% 智能流量 · 零分流损耗）</h3>
                  <p>所有请求均由智能选路执行，同时按同一请求时刻各节点的真实观测统计估算「最佳 URLTest」与「均衡 Hash」的反事实表现。</p>
                </div>
                <span className="smart-coverage-chip">基线观测覆盖率 <b>{fmtPct(globalEval.baselineCoverage, hasEval)}</b></span>
              </div>
              <div className="smart-compare-table">
                <div className="smart-compare-head"><span>策略</span><span>成功率</span><span>平均 TTFB</span><span>决策分歧率</span><span>智能预估节省延迟</span><span>智能预估避免失败</span></div>
                <div className="smart-compare-row is-primary">
                  <span><b>智能选路（实测）</b><em>Smart · Bandit</em></span>
                  <strong data-label="成功率">{fmtPct(globalEval.smartSuccessRate, hasEval)}</strong>
                  <strong data-label="平均 TTFB">{fmtMs(globalEval.smartAvgTtfbMs)}</strong>
                  <span data-label="决策分歧率">—（基准）</span>
                  <span data-label="P50 / P95">P50 {fmtMs(globalEval.smartP50TtfbMs)} / P95 {fmtMs(globalEval.smartP95TtfbMs)}</span>
                  <span data-label="故障挽救">挽救 {globalEval.failoversRescued ?? 0} 次</span>
                </div>
                <div className="smart-compare-row">
                  <span><b>最佳（影子估算）</b><em>URLTest 最低延迟</em></span>
                  <span data-label="成功率">{fmtPct(globalEval.urlTestEstSuccessRate, hasUrlEval)}</span>
                  <span data-label="平均 TTFB">{hasUrlEval ? fmtMs(globalEval.urlTestEstAvgTtfbMs) : "—"}</span>
                  <span data-label="决策分歧率">{fmtPct(globalEval.urlTestDisagreeRate, hasEval)}</span>
                  <strong data-label="预估节省延迟" className={!hasUrlEval ? "" : Number(globalEval.savedVsUrlTestMs || 0) >= 0 ? "is-good" : "is-warn"}>{fmtSaved(globalEval.savedVsUrlTestMs, hasUrlEval)}</strong>
                  <strong data-label="预估避免失败" className={!hasUrlEval ? "" : Number(globalEval.failuresAvoidedVsUrlTest || 0) >= 0 ? "is-good" : "is-warn"}>{fmtFailures(globalEval.failuresAvoidedVsUrlTest, hasUrlEval)}</strong>
                </div>
                <div className="smart-compare-row">
                  <span><b>均衡（影子估算）</b><em>ConsistentHash</em></span>
                  <span data-label="成功率">{fmtPct(globalEval.hashEstSuccessRate, hasHashEval)}</span>
                  <span data-label="平均 TTFB">{hasHashEval ? fmtMs(globalEval.hashEstAvgTtfbMs) : "—"}</span>
                  <span data-label="决策分歧率">{fmtPct(globalEval.hashDisagreeRate, hasEval)}</span>
                  <strong data-label="预估节省延迟" className={!hasHashEval ? "" : Number(globalEval.savedVsHashMs || 0) >= 0 ? "is-good" : "is-warn"}>{fmtSaved(globalEval.savedVsHashMs, hasHashEval)}</strong>
                  <strong data-label="预估避免失败" className={!hasHashEval ? "" : Number(globalEval.failuresAvoidedVsHash || 0) >= 0 ? "is-good" : "is-warn"}>{fmtFailures(globalEval.failuresAvoidedVsHash, hasHashEval)}</strong>
                </div>
              </div>
            </section>

            {smartData?.groups?.length > 0 ? (
              <>
                <div className="smart-group-bar">
                  <div className="smart-group-pills">
                    {smartData.groups.map(group => (
                      <button
                        key={group.name}
                        type="button"
                        className={`smart-group-pill ${activeSmart?.name === group.name ? "active" : ""}`}
                        onClick={() => setSmartGroup(group.name)}
                      >
                        <strong>{group.name}</strong>
                        <small>{group.activeCity ? `${group.activeCity} · ` : ""}{group.decisions} 次 · {group.memberCount} 节点</small>
                      </button>
                    ))}
                  </div>
                  {activeSmart && canManage && (
                    <button type="button" className="filter-button is-danger smart-reset-group" disabled={smartLoading} onClick={() => resetSmart(activeSmart.name)}>重置本组</button>
                  )}
                </div>

                {activeSmart && (
                  <div className="smart-detail-grid">
                    <section className="panel smart-nodes-panel">
                      <div className="smart-section-head">
                        <div>
                          <h3>{activeSmart.name} · 节点实时评分榜</h3>
                          <p>{activeSmart.activeCity ? <>锚定城市 <strong>{activeSmart.activeCity}</strong> · </> : null}当前首选 <strong>{activeSmart.activeBest || "—"}</strong> · 本组实测 TTFB {fmtMs(activeSmart.evaluation?.smartAvgTtfbMs)} · 较 URLTest {fmtSaved(activeSmart.evaluation?.savedVsUrlTestMs, Number(activeSmart.evaluation?.samples || 0) > 0)}</p>
                        </div>
                      </div>
                      <div className="smart-node-list">
                        {(activeSmart.nodes || []).map((node, idx) => {
                          const isOffline = node.reason === "节点离线";
                          const isDimmed = node.circuitOpen || isOffline;
                          return (
                          <div className={`smart-node-row ${isDimmed ? "is-tripped" : idx === 0 ? "is-top" : ""}`} key={node.name}>
                            <div className="smart-node-main">
                              <span className="smart-node-rank">{idx + 1}</span>
                              <div className="smart-node-copy">
                                <strong title={node.name}>{node.name}{node.city && <i className={node.city === activeSmart.activeCity ? "smart-city-badge is-active" : "smart-city-badge"}>{node.city}</i>}{node.pinned && <em>已固定</em>}</strong>
                                <div className="smart-node-metrics">
                                  <span>TTFB {fmtMs(node.ttfbMs)}</span>
                                  <span>建连 {fmtMs(node.dialMs)}</span>
                                  <span>Ping {node.urlTestMs ? `${node.urlTestMs} ms` : "—"}</span>
                                  <span>成功率 {Number(node.successRate || 0).toFixed(1)}%</span>
                                  <span>样本 {node.samples}</span>
                                  {node.activeConns > 0 && <span>并发 {node.activeConns}</span>}
                                </div>
                              </div>
                            </div>
                            <div className="smart-node-score">
                              <span className={`smart-reason-tag ${isDimmed ? "is-tripped" : ""}`}>{node.circuitOpen ? `熔断 ${node.cooldownSec}s` : node.reason}</span>
                              <div className="smart-score-bar-wrap">
                                <b>{Number(node.score || 0).toFixed(1)}</b>
                                <i><u style={{ width: `${Math.min(100, Math.max(0, Number(node.score || 0)))}%` }} /></i>
                              </div>
                            </div>
                          </div>
                          );
                        })}
                      </div>
                    </section>

                    <section className="panel smart-sites-panel">
                      <div className="smart-section-head">
                        <div>
                          <h3>站点学习记忆</h3>
                          <p>按 eTLD+1 独立记忆首选出口，隔离单站风控/丢包（最近 {activeSmart.sites?.length || 0} / 共 {activeSmart.siteCount || 0} 站）</p>
                        </div>
                      </div>
                      {activeSmart.sites?.length ? (
                        <div className="smart-site-table">
                          <div className="smart-site-head"><span>站点</span><span>首选节点</span><span>TTFB</span><span>成功率</span><span>样本</span></div>
                          {activeSmart.sites.map(site => (
                            <div className="smart-site-row" key={site.site}>
                              <code title={site.site}>{site.site}</code>
                              <span title={site.preferredNode}>{site.preferredNode}</span>
                              <b data-label="TTFB">{fmtMs(site.ttfbMs)}</b>
                              <b data-label="成功率">{Number(site.successRate || 0).toFixed(1)}%</b>
                              <small data-label="样本">{site.samples}</small>
                            </div>
                          ))}
                        </div>
                      ) : (
                        <div className="empty-rules">暂无站点记忆；产生经过该智能组的真实流量后会自动学习。</div>
                      )}
                    </section>
                  </div>
                )}
              </>
            ) : (
              <section className="panel empty-rules">尚未检测到「*智能」策略组，请确认配置中包含地区智能策略组并已激活。</section>
            )}
          </>
        )}
      </div>
      )}
    </div>
  );
}

const shanghaiTime = (timestamp) => timestamp ? new Intl.DateTimeFormat("zh-CN", { timeZone: "Asia/Shanghai", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false }).format(new Date(timestamp * 1000)) : "尚无记录";
const shanghaiDateTime = (timestamp) => timestamp ? new Intl.DateTimeFormat("zh-CN", { timeZone: "Asia/Shanghai", year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false }).format(new Date(timestamp * 1000)) : "—";

const DEMO_GATEWAY = {
  runtime: {
    startedAt: Date.parse("2026-08-10T05:30:23+08:00") / 1000, uptimeSeconds: 57180, online: true, version: "1.10.0",
    health: demoDashboard.status.health,
    total: 6.3 * 1024 ** 4, activeExits: 6,
    access: [
      { id: "gateway", name: "透明网关", up: 1.7 * 1024 ** 4, down: 2.2 * 1024 ** 4, total: 3.9 * 1024 ** 4, currentUpRate: 7680, currentDownRate: 270336, peakUpRate: 112 * 1024 ** 2, peakDownRate: 112 * 1024 ** 2, devices: ["workstation", "compute-a", "compute-b", "nas-storage", "login-1"] },
      { id: "proxy", name: "显式代理", up: 0.7 * 1024 ** 3, down: 1.6 * 1024 ** 3, total: 2.3 * 1024 ** 3, currentUpRate: 1200, currentDownRate: 44000, peakUpRate: 9.8 * 1024 ** 2, peakDownRate: 24.1 * 1024 ** 2, devices: ["laptop-1", "laptop-2", "mobile-1", "mobile-2", "dev-box", "build-runner"] },
      { id: "unknown", name: "未识别来源", up: 1.1 * 1024 ** 4, down: 1.3 * 1024 ** 4, total: 2.4 * 1024 ** 4, currentUpRate: 0, currentDownRate: 0, peakUpRate: 42 * 1024 ** 2, peakDownRate: 68 * 1024 ** 2, devices: [] },
    ],
    exits: [
      { name: "DIRECT", up: 3.0 * 1024 ** 4, down: 1.9 * 1024 ** 4, total: 4.9 * 1024 ** 4, currentUpRate: 7680, currentDownRate: 270336, peakUpRate: 113 * 1024 ** 2, peakDownRate: 121 * 1024 ** 2, activeConnections: 26 },
      { name: "🇺🇸 美国西雅图 国际专线", up: 24 * 1024 ** 3, down: 93 * 1024 ** 3, total: 117 * 1024 ** 3, currentUpRate: 2100, currentDownRate: 58200, peakUpRate: 14 * 1024 ** 2, peakDownRate: 46 * 1024 ** 2, activeConnections: 5 },
      { name: "🇺🇸 美国圣何塞 国际专线", up: 19 * 1024 ** 3, down: 84 * 1024 ** 3, total: 103 * 1024 ** 3, currentUpRate: 1400, currentDownRate: 34200, peakUpRate: 11 * 1024 ** 2, peakDownRate: 39 * 1024 ** 2, activeConnections: 3 },
      { name: "🇺🇸 美国 12", up: 11.4 * 1024 ** 3, down: 54 * 1024 ** 3, total: 65.4 * 1024 ** 3, currentUpRate: 0, currentDownRate: 0, peakUpRate: 8.2 * 1024 ** 2, peakDownRate: 28 * 1024 ** 2, activeConnections: 0 },
      { name: "🇺🇸 美国洛杉矶 03", up: 9.6 * 1024 ** 3, down: 52 * 1024 ** 3, total: 61.6 * 1024 ** 3, currentUpRate: 960, currentDownRate: 19400, peakUpRate: 7.5 * 1024 ** 2, peakDownRate: 25 * 1024 ** 2, activeConnections: 4 },
      { name: "🇯🇵 日本东京 01", up: 8.2 * 1024 ** 3, down: 49.4 * 1024 ** 3, total: 57.6 * 1024 ** 3, currentUpRate: 480, currentDownRate: 12400, peakUpRate: 6.1 * 1024 ** 2, peakDownRate: 22 * 1024 ** 2, activeConnections: 2 },
      { name: "🇭🇰 香港专线 02", up: 7.0 * 1024 ** 3, down: 39.5 * 1024 ** 3, total: 46.5 * 1024 ** 3, currentUpRate: 310, currentDownRate: 9800, peakUpRate: 5.4 * 1024 ** 2, peakDownRate: 19 * 1024 ** 2, activeConnections: 1 },
      { name: "🇸🇬 新加坡 04", up: 4.1 * 1024 ** 3, down: 24.9 * 1024 ** 3, total: 29.0 * 1024 ** 3, currentUpRate: 0, currentDownRate: 0, peakUpRate: 3.1 * 1024 ** 2, peakDownRate: 14 * 1024 ** 2, activeConnections: 0 },
    ],
  },
  events: {
    total: 6, retentionDays: 90, events: [
      { id: 1, level: "info", category: "strategy", title: "策略已切换", message: "🇺🇸 美国最佳 现在指向 🇺🇸 奶昔-美国西雅图 04", createdAt: Date.parse("2026-08-13T03:07:16+08:00") / 1000 },
      { id: 2, level: "info", category: "gateway", title: "网关已连接", message: "mihomo 控制面和流量采集均已恢复。", createdAt: Date.parse("2026-08-13T02:47:10+08:00") / 1000 },
      { id: 3, level: "error", category: "mihomo", title: "节点连接失败", message: "proxy 🇺🇸 奶昔-美国洛杉矶 03: connection refused", createdAt: Date.parse("2026-08-13T02:43:39+08:00") / 1000 },
      { id: 4, level: "warning", category: "mihomo", title: "节点连接超时", message: "dial timeout while connecting to upstream proxy", createdAt: Date.parse("2026-08-13T02:42:18+08:00") / 1000 },
    ],
  },
};

function GatewayPage({ canManage, onCheckHealth, checkingHealth }) {
  const [aliases, setAliases] = useState({});
  const [devices, setDevices] = useState([]);
  const [message, setMessage] = useState("");
  const [tab, setTab] = useState("runtime");
  const [runtime, setRuntime] = useState(null);
  const [events, setEvents] = useState({ events: [], total: 0, retentionDays: 90 });
  const [eventLevel, setEventLevel] = useState("all");
  const [eventQuery, setEventQuery] = useState("");
  const [openRows, setOpenRows] = useState(new Set(["access:gateway", "exit:DIRECT"]));
  const [regionBusy, setRegionBusy] = useState(false);
  const [healthBusy, setHealthBusy] = useState(false);
  const [geoip, setGeoip] = useState(null);
  const loadRegionTab = async () => {
    try { setGeoip(await api.geoipMmdb()); }
    catch (error) { if (!DEMO_MODE) setMessage(error.message); }
  };
  useEffect(() => { if (tab === "regions") loadRegionTab(); }, [tab]);
  const uploadMmdb = async (file) => {
    setRegionBusy(true); setMessage("");
    try { setGeoip(await api.geoipMmdbUpload(file)); setMessage("GeoIP 离线地区库已更新。"); }
    catch (error) { setMessage(error.message); }
    finally { setRegionBusy(false); }
  };
  const deleteMmdb = async () => {
    setRegionBusy(true); setMessage("");
    try { setGeoip(await api.geoipMmdbDelete()); setMessage("已删除离线地区库，回退到在线解析。"); }
    catch (error) { setMessage(error.message); }
    finally { setRegionBusy(false); }
  };
  const downloadMmdb = async () => {
    setRegionBusy(true); setMessage("");
    try { setGeoip(await api.geoipMmdbDownload()); setMessage("已从默认源下载并安装 GeoIP 离线地区库。"); }
    catch (error) { setMessage(error.message); }
    finally { setRegionBusy(false); }
  };
  const loadDevices = () => api.deviceAliases().then(result => { setAliases(result.aliases || {}); setDevices(result.devices || []); }).catch(error => {
    if (DEMO_MODE) {
      const sample = [
        { ip: "192.168.1.20", name: "workstation", sourceType: "gateway", active: 3, lastSeen: Date.now() / 1000 },
        { ip: "192.168.1.30", name: "compute-node", sourceType: "gateway", active: 1, lastSeen: Date.now() / 1000 },
        { ip: "10.10.0.12", name: "remote-client", sourceType: "proxy", active: 2, lastSeen: Date.now() / 1000 },
      ];
      setDevices(sample); setAliases(Object.fromEntries(sample.map(item => [item.ip, item.name])));
    } else setMessage(error.message);
  });
  const loadRuntime = () => api.gatewayRuntime().then(data => { setRuntime(data); setMessage(""); }).catch(error => { if (DEMO_MODE) setRuntime(DEMO_GATEWAY.runtime); else setMessage(error.message); });
  const runHealthCheck = async () => {
    setHealthBusy(true); setMessage("");
    try {
      const next = onCheckHealth ? await onCheckHealth() : (await api.checkGatewayHealth()).health;
      if (next) setRuntime(current => current ? { ...current, health: next } : current);
    } catch (error) {
      if (!DEMO_MODE) setMessage(error.message);
    } finally {
      setHealthBusy(false);
    }
  };
  const loadEvents = () => api.gatewayEvents({ level: eventLevel, query: eventQuery }).then(setEvents).catch(error => { if (DEMO_MODE) setEvents({ ...DEMO_GATEWAY.events, events: DEMO_GATEWAY.events.events.filter(item => eventLevel === "all" || item.level === eventLevel) }); else setMessage(error.message); });
  useEffect(() => { loadDevices(); loadRuntime(); loadEvents(); }, []);
  useEffect(() => { if (tab !== "runtime") return undefined; const timer = setInterval(loadRuntime, 5000); return () => clearInterval(timer); }, [tab]);
  useEffect(() => { if (tab === "events") loadEvents(); }, [tab, eventLevel]);
  const save = async () => {
    try { const result = await api.saveDeviceAliases(aliases); setAliases(result.aliases); setMessage("设备名称已保存，仪表盘会在下一次采样时更新。"); }
    catch (error) { setMessage(error.message); }
  };
  const toggleRow = key => setOpenRows(current => { const next = new Set(current); next.has(key) ? next.delete(key) : next.add(key); return next; });
  const known = [...new Map(devices.map(device => [device.ip, device])).values()];
  const statRow = (item, kind) => { const key = `${kind}:${item.id || item.name}`; const open = openRows.has(key); return <article className={`runtime-row ${open ? "open" : ""}`} key={key}><button className="runtime-row-head" onClick={() => toggleRow(key)}><span className={`runtime-mark ${kind}`}><i /></span><span><strong>{item.name}</strong><small>{kind === "access" ? `${item.devices?.length || 0} 台设备` : `${item.activeConnections || 0} 条活跃连接`}</small></span><b>{bytes(item.total)}</b><CaretDown /></button>{open && <div className="runtime-row-detail"><span><small>上传</small><strong>{bytes(item.up)}</strong></span><span><small>下载</small><strong>{bytes(item.down)}</strong></span><span><small>当前速度</small><strong>↑ {rate(item.currentUpRate)} · ↓ {rate(item.currentDownRate)}</strong></span><span><small>峰值速度</small><strong>↑ {rate(item.peakUpRate)} · ↓ {rate(item.peakDownRate)}</strong></span>{kind === "access" && item.devices?.length > 0 && <p>{item.devices.join(" · ")}</p>}</div>}</article>; };
  return <div className="page-content gateway-page">
    <div className="gateway-workspace-head">
      <h2>网关设置</h2>
      <Tabs value={tab} onValueChange={setTab} variant="segment" className="beui-tabs-host">
        <TabsList>
          {canManage && <TabsTrigger value="proxy" className="px-3.5 py-1.5 text-xs font-semibold whitespace-nowrap">代理接入</TabsTrigger>}
          {canManage && <TabsTrigger value="agent" className="px-3.5 py-1.5 text-xs font-semibold whitespace-nowrap">AI Agent</TabsTrigger>}
          {[["runtime", "运行统计"], ["events", "事件记录"], ["devices", "设备管理"], ["regions", "地区库"]].map(([id, label]) => (
            <TabsTrigger key={id} value={id} className="px-3.5 py-1.5 text-xs font-semibold whitespace-nowrap">{label}</TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
      {tab === "devices" && canManage && <button className="primary-button" onClick={save}><CheckCircle /> 保存名称</button>}
      {tab === "runtime" && <RefreshButton onRefresh={loadRuntime} aria-label="刷新运行统计" labels={{ refresh: "刷新", refreshing: "刷新中", updated: "已更新" }} className="h-9 rounded-lg px-3 text-xs font-medium" />}
      {tab === "events" && <RefreshButton onRefresh={loadEvents} aria-label="刷新事件" labels={{ refresh: "刷新", refreshing: "刷新中", updated: "已更新" }} className="h-9 rounded-lg px-3 text-xs font-medium" />}
    </div>
    {message && <div className="inline-message">{message}</div>}
    {tab === "proxy" && canManage && <ProxyAccessPanel />}
    {tab === "agent" && canManage && <AgentAccessPanel />}
    {tab === "runtime" && (
      <GatewayRuntimePanel
        runtime={runtime}
        healthBusy={healthBusy}
        checkingHealth={checkingHealth}
        onRunHealthCheck={runHealthCheck}
      />
    )}
    {tab === "events" && <div className="gateway-events"><div className="event-toolbar"><div className="range-tabs">{[["all","全部"],["info","信息"],["warning","警告"],["error","错误"]].map(([value,label]) => <button key={value} className={eventLevel === value ? "active" : ""} onClick={() => setEventLevel(value)}>{label}</button>)}</div><form className="event-search" onSubmit={event => { event.preventDefault(); loadEvents(); }}><MagnifyingGlass /><input value={eventQuery} onChange={event => setEventQuery(event.target.value)} placeholder="搜索事件" /></form></div><section className="panel event-list">{events.events.length ? events.events.map(item => <article className={`event-row ${item.level}`} key={item.id}><span className="event-level">{item.level === "error" ? "错误" : item.level === "warning" ? "警告" : "信息"}</span><div><strong>{item.title}</strong>{item.message && <p>{item.message}</p>}<time>{shanghaiDateTime(item.createdAt)}</time></div></article>) : <div className="event-empty">没有符合条件的事件</div>}</section></div>}
    {tab === "devices" && <><section className="panel gateway-summary"><div><span>默认网关</span><strong>192.168.31.190</strong></div><div><span>透明 DNS</span><strong>198.18.0.2</strong></div><div><span>运行模式</span><strong>TUN + 显式代理</strong></div></section><section className="panel managed-devices"><div className="panel-heading"><h2>已识别设备</h2></div><div className="device-editor-head"><span>来源 IP</span><span>设备名称</span><span>接入方式</span><span>活跃连接</span><span>最后活动</span></div>{known.map(device => <div className="device-editor-row" key={device.ip}><code>{device.ip}</code><input disabled={!canManage} value={aliases[device.ip] ?? device.name ?? ""} onChange={event => setAliases(current => ({ ...current, [device.ip]: event.target.value }))} /><span className={`device-source ${device.sourceType || "unknown"}`}><i />{device.sourceType === "proxy" ? "显式代理" : device.sourceType === "gateway" ? "局域网网关" : "未知"}</span><span className={device.active ? "device-active" : "device-idle"}>{device.active || 0}</span><time>{device.active ? "正在活动" : shanghaiTime(device.lastSeen)}</time></div>)}</section></>}
    {tab === "regions" && <div className="gateway-kernel">
      <section className="panel kernel-panel">
        <div className="kernel-panel-head"><h2>GeoIP 离线地区库</h2><div className="kernel-panel-actions"><button className="primary-button" disabled={regionBusy} onClick={downloadMmdb}>下载默认库</button><label className="filter-button"><input type="file" accept=".mmdb" hidden onChange={event => event.target.files?.[0] && uploadMmdb(event.target.files[0])} />上传 .mmdb</label>{geoip?.enabled && <button className="filter-button danger-link" onClick={() => confirm("删除离线地区库？将回退到在线解析。") && deleteMmdb()}>删除</button>}</div></div>
        {geoip?.downloadUrl && <div className="kernel-hint">默认库来源：<code>{geoip.downloadUrl}</code>（wp-statistics/GeoLite2-City，定时更新）</div>}
        <div className="kernel-grid">
          <span><small>状态</small><strong>{geoip?.enabled ? "离线库可用" : "未启用（在线兜底）"}</strong></span>
          <span><small>文件</small><strong>{geoip?.path ? geoip.path.split("/").pop() : "—"}</strong></span>
          <span><small>大小</small><strong>{geoip?.size ? `${(geoip.size / 1024 / 1024).toFixed(1)} MiB` : "—"}</strong></span>
          <span><small>更新时间</small><strong>{geoip?.modifiedAt ? shanghaiTime(geoip.modifiedAt) : "—"}</strong></span>
        </div>
      </section>
    </div>}
  </div>;
}

const DEMO_SUBSCRIPTIONS = {
  subscriptions: [{
    id: "demo-provider", owner: "demo", name: "Example Provider", maskedUrl: "https://provider.example.com/••••",
    interval: 21600, enabled: true, gatewayEnabled: true, sourceFormat: "surge", nodeCount: 14, rawNodeCount: 16,
    filter: { includeRegex: "", excludeRegex: "剩余流量|到期|官网", excludeKeywords: ["套餐"], renameRules: [] },
    filterSource: "ai", filterPreview: { total: 16, kept: 14, excluded: 2, renamed: 0, excludedPreview: ["剩余流量 454 GB", "到期 2026-08-31"], keptPreview: [] },
    aiAnalysis: { reason: "识别并排除流量与到期提示节点。", confidence: 0.94, provider: "deepseek", model: "deepseek-chat" },
    usage: { upload: 31 * 1024 ** 3, download: 202 * 1024 ** 3, total: 687 * 1024 ** 3, expire: Date.parse("2026-08-31T21:48:00+08:00") / 1000 },
    fetchedAt: Date.parse("2026-08-12T23:15:00+08:00") / 1000, lastError: null,
    health: {
      level: "healthy",
      label: "健康",
      reason: "14/14 可用 · 184 ms",
      activeInGateway: true,
      aliveNodes: 14,
      testedNodes: 14,
      totalNodes: 14,
      availability: 1,
      medianDelayMs: 184,
      bestDelayMs: 142,
      checkedAt: Date.parse("2026-08-12T23:16:00+08:00") / 1000,
      issues: [],
    },
    deliveryPaths: { surge: "#demo-surge", clash: "#demo-clash" },
  }],
  summary: { count: 2, nodes: 32, healthy: 2, healthyCount: 2, degradedCount: 0, errorCount: 0, pendingCount: 0, gateway: "组合 · 主力双线路池" },
  ai: { provider: "deepseek", providerLabel: "DeepSeek", model: "deepseek-chat", configured: true },
};

const DEMO_COMBOS = [{
  id: "demo-combo-1",
  ownerId: 1,
  owner: "demo",
  name: "主力双线路池",
  subscriptionIds: ["demo-provider"],
  prefixMode: "provider",
  enabled: true,
  gatewayEnabled: true,
  lastError: null,
  pool: {
    nodeCount: 14,
    subscriptionCount: 1,
    countries: [
      { country: "美国", flag: "🇺🇸", count: 6 },
      { country: "日本", flag: "🇯🇵", count: 4 },
      { country: "香港", flag: "🇭🇰", count: 4 },
    ],
    members: [
      { id: "demo-provider", name: "Example Provider", nodeCount: 14, missing: false, lastError: null },
    ],
  },
  health: {
    level: "healthy",
    label: "健康",
    reason: "14/14 可用 · 184 ms",
    activeInGateway: true,
    aliveNodes: 14,
    testedNodes: 14,
    totalNodes: 14,
    availability: 1,
    medianDelayMs: 184,
    bestDelayMs: 142,
    checkedAt: Date.parse("2026-08-12T23:16:00+08:00") / 1000,
    issues: [],
  },
  deliveryPaths: { surge: "#demo-combo-surge", clash: "#demo-combo-clash" },
}];

const filterEditorFrom = (item, workspace = null) => {
  const config = workspace?.filter || item.filter || {};
  const preview = workspace?.preview || item.filterPreview || { total: item.rawNodeCount || item.nodeCount || 0, kept: item.nodeCount || 0, excluded: 0, renamed: 0 };
  return {
    id: item.id,
    name: item.name,
    includeRegex: config.includeRegex || "",
    excludeRegex: config.excludeRegex || "",
    excludeKeywords: (config.excludeKeywords || []).join("\n"),
    renameRules: (config.renameRules || []).map(rule => `${rule.pattern} => ${rule.replacement}`).join("\n"),
    instruction: "",
    source: item.filterSource || "manual",
    preview,
    analysis: item.aiAnalysis || {},
    aiBusy: false,
  };
};

const parseRenameRules = value => value.split("\n").map(line => {
  const divider = line.indexOf("=>");
  if (divider < 0) return null;
  const pattern = line.slice(0, divider).trim();
  return pattern ? { pattern, replacement: line.slice(divider + 2).trim() } : null;
}).filter(Boolean);

const filterPayloadFromEditor = editor => ({
  includeRegex: editor.includeRegex.trim(),
  excludeRegex: editor.excludeRegex.trim(),
  excludeKeywords: editor.excludeKeywords.split(/[\n,，]/).map(item => item.trim()).filter(Boolean),
  renameRules: parseRenameRules(editor.renameRules),
  source: editor.source,
});

const filterEditorSignature = editor => editor ? JSON.stringify([
  editor.id,
  editor.includeRegex,
  editor.excludeRegex,
  editor.excludeKeywords,
  editor.renameRules,
]) : "";

function SubscriptionMenuPopover({ anchor, children }) {
  const popoverRef = useRef(null);
  const [position, setPosition] = useState({ top: 0, left: 0, width: 206, visibility: "hidden" });

  useLayoutEffect(() => {
    if (!anchor) return undefined;
    const updatePosition = () => {
      const popover = popoverRef.current;
      if (!popover || !anchor.isConnected) return;
      const viewport = window.visualViewport;
      const viewportTop = viewport?.offsetTop || 0;
      const viewportLeft = viewport?.offsetLeft || 0;
      const viewportWidth = viewport?.width || window.innerWidth;
      const viewportHeight = viewport?.height || window.innerHeight;
      const margin = 12;
      const gap = 8;
      const width = Math.min(window.innerWidth <= 720 ? 224 : 206, viewportWidth - margin * 2);
      const anchorRect = anchor.getBoundingClientRect();
      const measuredHeight = Math.max(popover.scrollHeight + 2, popover.offsetHeight, 218);
      const maxHeight = Math.max(120, viewportHeight - margin * 2);
      const height = Math.min(measuredHeight, maxHeight);
      const roomBelow = viewportTop + viewportHeight - margin - anchorRect.bottom - gap;
      const roomAbove = anchorRect.top - viewportTop - margin - gap;
      const openUpward = roomBelow < height && roomAbove > roomBelow;
      const preferredTop = openUpward ? anchorRect.top - gap - height : anchorRect.bottom + gap;
      const top = Math.min(
        viewportTop + viewportHeight - margin - height,
        Math.max(viewportTop + margin, preferredTop),
      );
      const left = Math.min(
        viewportLeft + viewportWidth - margin - width,
        Math.max(viewportLeft + margin, anchorRect.right - width),
      );
      setPosition({ top, left, width, maxHeight, visibility: "visible" });
    };

    updatePosition();
    const frame = window.requestAnimationFrame(updatePosition);
    const resizeObserver = new ResizeObserver(updatePosition);
    resizeObserver.observe(popoverRef.current);
    window.addEventListener("resize", updatePosition);
    window.addEventListener("scroll", updatePosition, true);
    window.visualViewport?.addEventListener("resize", updatePosition);
    window.visualViewport?.addEventListener("scroll", updatePosition);
    return () => {
      window.cancelAnimationFrame(frame);
      resizeObserver.disconnect();
      window.removeEventListener("resize", updatePosition);
      window.removeEventListener("scroll", updatePosition, true);
      window.visualViewport?.removeEventListener("resize", updatePosition);
      window.visualViewport?.removeEventListener("scroll", updatePosition);
    };
  }, [anchor]);

  return createPortal(
    <div ref={popoverRef} className="subscription-menu-popover is-floating" role="menu" style={position}>{children}</div>,
    document.body,
  );
}

function SubscriptionsPage({ user, onStrategiesChanged }) {
  const [data, setData] = useState({ subscriptions: [], summary: { count: 0, nodes: 0, healthy: 0, gateway: null } });
  const [combos, setCombos] = useState([]);
  const [comboEditor, setComboEditor] = useState(null);
  const [editor, setEditor] = useState(null);
  const [busy, setBusy] = useState("");
  const [message, setMessage] = useState("");
  const [error, setError] = useState(false);
  const [openMenu, setOpenMenu] = useState(null);
  const [filterEditor, setFilterEditor] = useState(null);
  const [aiEditor, setAiEditor] = useState(null);
  const [g94Editor, setG94Editor] = useState(null);
  const loadCombos = async () => {
    try {
      const result = await api.combos();
      setCombos(result.combos || []);
    } catch {
      if (DEMO_MODE) setCombos((current) => current.length ? current : DEMO_COMBOS);
    }
  };
  const load = async () => {
    try { setData(await api.subscriptions()); setError(false); }
    catch (caught) {
      if (DEMO_MODE) { setData(DEMO_SUBSCRIPTIONS); setMessage(""); setError(false); }
      else { setMessage(caught.message); setError(true); }
    }
    await loadCombos();
  };
  useEffect(() => { load(); }, []);
  useEffect(() => {
    const closeMenu = event => {
      if (!event.target.closest(".subscription-menu, .subscription-menu-popover")) setOpenMenu(null);
    };
    const closeOnEscape = event => { if (event.key === "Escape") setOpenMenu(null); };
    document.addEventListener("pointerdown", closeMenu);
    document.addEventListener("keydown", closeOnEscape);
    return () => {
      document.removeEventListener("pointerdown", closeMenu);
      document.removeEventListener("keydown", closeOnEscape);
    };
  }, []);
  useEffect(() => {
    if (!filterEditor?.id || filterEditor.aiBusy || DEMO_MODE) return undefined;
    const signature = filterEditorSignature(filterEditor);
    const subscriptionId = filterEditor.id;
    const payload = filterPayloadFromEditor(filterEditor);
    const timer = window.setTimeout(async () => {
      setFilterEditor(current => filterEditorSignature(current) === signature ? { ...current, previewBusy: true, previewError: "" } : current);
      try {
        const result = await api.previewSubscriptionFilter(subscriptionId, payload);
        setFilterEditor(current => filterEditorSignature(current) === signature ? { ...current, preview: result.preview, previewBusy: false, previewError: "" } : current);
      } catch (caught) {
        setFilterEditor(current => filterEditorSignature(current) === signature ? { ...current, previewBusy: false, previewError: caught.message } : current);
      }
    }, 350);
    return () => window.clearTimeout(timer);
  }, [filterEditor?.id, filterEditor?.includeRegex, filterEditor?.excludeRegex, filterEditor?.excludeKeywords, filterEditor?.renameRules, filterEditor?.aiBusy]);
  const run = async (key, action, success) => {
    setBusy(key); setMessage(""); setError(false);
    try { const result = await action(); await load(); setMessage(typeof success === "function" ? success(result) : success); return true; }
    catch (caught) { setMessage(caught.message); setError(true); return false; }
    finally { setBusy(""); }
  };
  const save = async (event) => {
    event.preventDefault();
    const payload = { name: editor.name, interval: Number(editor.interval), enabled: editor.enabled, urlRepeatable: Boolean(editor.urlRepeatable) };
    if (!editor.id || editor.url) payload.url = editor.url;
    const ok = await run(editor.id || "create", () => editor.id ? api.updateSubscription(editor.id, payload) : api.createSubscription(payload), result => result.subscription?.lastError ? `订阅已保存，但首次拉取失败：${result.subscription.lastError}` : editor.id ? "订阅设置已更新。" : "订阅已添加并完成首次解析。");
    if (ok) setEditor(null);
  };
  const openFilter = async (item) => {
    setOpenMenu(null); setBusy(`filter-${item.id}`); setMessage(""); setError(false);
    try {
      const workspace = await api.subscriptionFilter(item.id);
      setFilterEditor(filterEditorFrom(item, workspace));
    } catch (caught) {
      if (DEMO_MODE) setFilterEditor(filterEditorFrom(item));
      else { setMessage(caught.message); setError(true); }
    } finally { setBusy(""); }
  };
  const analyzeFilter = async () => {
    const current = filterEditor;
    setFilterEditor({ ...current, aiBusy: true });
    try {
      const result = await api.analyzeSubscriptionFilter(current.id, current.instruction);
      const suggestion = result.analysis;
      setFilterEditor({
        ...current,
        includeRegex: suggestion.filter.includeRegex || "",
        excludeRegex: suggestion.filter.excludeRegex || "",
        excludeKeywords: (suggestion.filter.excludeKeywords || []).join("\n"),
        renameRules: (suggestion.filter.renameRules || []).map(rule => `${rule.pattern} => ${rule.replacement}`).join("\n"),
        source: "ai",
        preview: suggestion.preview,
        analysis: suggestion,
        aiBusy: false,
      });
    } catch (caught) {
      if (DEMO_MODE) {
        setFilterEditor({
          ...current,
          excludeRegex: "剩余流量|到期|官网|套餐",
          source: "ai",
          preview: { total: 16, kept: 14, excluded: 2, renamed: 0, excludedPreview: ["剩余流量 454 GB", "到期 2026-08-31"] },
          analysis: { reason: "识别到两个套餐信息节点，建议从交付配置中排除。", confidence: 0.94, provider: "deepseek", model: "deepseek-chat" },
          aiBusy: false,
        });
      } else {
        setFilterEditor({ ...current, aiBusy: false });
        setMessage(caught.message); setError(true);
      }
    }
  };
  const saveFilter = async (event) => {
    event.preventDefault();
    const current = filterEditor;
    const payload = filterPayloadFromEditor(current);
    setBusy(`filter-${current.id}`);
    try {
      if (!DEMO_MODE) await api.updateSubscriptionFilter(current.id, payload);
      await load();
      setFilterEditor(null); setMessage("节点过滤已保存，交付配置与网关节点库存已同步更新。"); setError(false);
    } catch (caught) { setMessage(caught.message); setError(true); }
    finally { setBusy(""); }
  };
  const openAISettings = async () => {
    setBusy("ai-settings"); setMessage(""); setError(false);
    try {
      const result = await api.aiSettings();
      setAiEditor({ ...result.settings, originalProvider: result.settings.provider, originalKeyConfigured: result.settings.apiKeyConfigured, apiKey: "", clearApiKey: false });
    } catch (caught) {
      if (DEMO_MODE) setAiEditor({ provider: "deepseek", originalProvider: "deepseek", model: "deepseek-chat", apiKeyConfigured: true, originalKeyConfigured: true, apiKey: "", clearApiKey: false });
      else { setMessage(caught.message); setError(true); }
    } finally { setBusy(""); }
  };
  const saveAISettings = async (event) => {
    event.preventDefault();
    setBusy("ai-settings-save");
    try {
      const payload = { provider: aiEditor.provider, model: aiEditor.model, clearApiKey: aiEditor.clearApiKey };
      if (aiEditor.apiKey) payload.apiKey = aiEditor.apiKey;
      if (!DEMO_MODE) await api.updateAISettings(payload);
      await load(); setAiEditor(null); setMessage("AI 模型配置已保存。"); setError(false);
    } catch (caught) { setMessage(caught.message); setError(true); }
    finally { setBusy(""); }
  };
  const openG94Settings = async () => {
    setBusy("g94-settings"); setMessage(""); setError(false);
    try {
      const result = await api.g94Status();
      const g94 = result.g94 || {};
      setG94Editor({
        mode: g94.configured ? "manage" : "bootstrap",
        installScriptUrl: "",
        name: "G94 Cloud",
        activateGateway: true,
        enabled: g94.enabled ?? true,
        tunnelEnabled: g94.tunnelEnabled ?? true,
        apiBaseUrl: g94.apiBaseUrl || "https://www.g94cloud.com",
        gatewayUrl: g94.gatewayUrl || "wss://frp.g94cloud.com/tunnel",
        nexusUuid: g94.nexusUuid || "",
        nexusSecret: "",
        subscriptionUrl: "",
        status: g94,
      });
    } catch (caught) {
      setMessage(caught.message); setError(true);
    } finally { setBusy(""); }
  };
  const submitG94 = async (event) => {
    event.preventDefault();
    setBusy("g94-save"); setMessage(""); setError(false);
    try {
      if (g94Editor.mode === "bootstrap") {
        const result = await api.bootstrapG94({
          installScriptUrl: g94Editor.installScriptUrl,
          name: g94Editor.name || "G94 Cloud",
          tunnelEnabled: Boolean(g94Editor.tunnelEnabled),
          activateGateway: Boolean(g94Editor.activateGateway),
        });
        await load();
        if (onStrategiesChanged && g94Editor.activateGateway) await onStrategiesChanged();
        setG94Editor(null);
        setMessage(`G94 接入完成：已同步 ${result.g94?.mantleNodeCount ?? 0} 条 Mantle 专线${g94Editor.activateGateway ? "并设为网关节点源" : ""}。`);
      } else {
        await api.updateG94({
          enabled: Boolean(g94Editor.enabled),
          tunnelEnabled: Boolean(g94Editor.tunnelEnabled),
          apiBaseUrl: g94Editor.apiBaseUrl,
          gatewayUrl: g94Editor.gatewayUrl,
          nexusUuid: g94Editor.nexusUuid,
          nexusSecret: g94Editor.nexusSecret || undefined,
          subscriptionUrl: g94Editor.subscriptionUrl || undefined,
        });
        await load();
        setG94Editor(null);
        setMessage("G94 Nexus 运行配置已更新。");
      }
    } catch (caught) {
      setMessage(caught.message); setError(true);
    } finally { setBusy(""); }
  };
  const copyDelivery = async (item, client) => {
    const delivery = new URL(item.deliveryPaths?.[client], location.origin).toString();
    const label = client === "surge" ? "Surge" : "Clash/Mihomo";
    try { await navigator.clipboard.writeText(delivery); setMessage(`${label} 完整配置地址已复制。`); setError(false); }
    catch { setMessage(`复制失败，请手动复制：${delivery}`); setError(true); }
  };
  const copyGatewayPoolDelivery = async (pool, client) => {
    const path = pool?.deliveryPaths?.[client];
    if (!path) return;
    const delivery = new URL(path, location.origin).toString();
    const label = client === "surge" ? "Surge" : "Clash/Mihomo";
    try { await navigator.clipboard.writeText(delivery); setMessage(`网关混合节点池 ${label} 交付地址已复制。`); setError(false); }
    catch { setMessage(`复制失败，请手动复制：${delivery}`); setError(true); }
  };
  const probeGatewayPool = async () => {
    setBusy("gateway-pool-health"); setMessage(""); setError(false);
    try {
      await api.checkGatewayPoolHealth();
      await load();
      setMessage("网关混合节点池全部活跃订阅测活完成。");
    } catch (caught) {
      if (DEMO_MODE) setMessage("网关混合节点池测活完成。");
      else { setMessage(caught.message); setError(true); }
    } finally { setBusy(""); }
  };
  const checkSubHealth = async (item) => {
    setBusy(`health-${item.id}`); setMessage(""); setError(false);
    try {
      const result = await api.checkSubscriptionHealth(item.id);
      if (result?.subscription) {
        setData(current => ({
          ...current,
          subscriptions: (current.subscriptions || []).map(row => row.id === item.id ? result.subscription : row),
        }));
      }
      const reason = result?.health?.reason;
      setMessage(reason ? `「${item.name}」测活完成：${reason}` : `「${item.name}」健康检查完成。`);
    } catch (caught) {
      if (DEMO_MODE) setMessage(`「${item.name}」测活完成：14/14 可用 · 184 ms`);
      else { setMessage(caught.message); setError(true); }
    } finally { setBusy(""); }
  };
  const saveCombo = async (event) => {
    event.preventDefault();
    if (!comboEditor?.subscriptionIds?.length) {
      setMessage("请至少选择一个成员订阅。");
      setError(true);
      return;
    }
    const payload = {
      name: comboEditor.name.trim(),
      subscriptionIds: comboEditor.subscriptionIds,
      prefixMode: comboEditor.prefixMode || "provider",
    };
    const ok = await run(
      comboEditor.id ? `combo-save-${comboEditor.id}` : "combo-create",
      async () => {
        if (DEMO_MODE) {
          const members = payload.subscriptionIds.map((sid) => {
            const found = (data.subscriptions || []).find((s) => s.id === sid);
            return { id: sid, name: found?.name || sid, nodeCount: found?.nodeCount || 0, missing: false };
          });
          const totalNodes = members.reduce((sum, m) => sum + m.nodeCount, 0);
          const next = {
            id: comboEditor.id || `demo-combo-${Date.now()}`,
            owner: user?.username || "demo",
            name: payload.name,
            subscriptionIds: payload.subscriptionIds,
            prefixMode: payload.prefixMode,
            enabled: true,
            gatewayEnabled: Boolean(comboEditor.gatewayEnabled),
            pool: { nodeCount: totalNodes, subscriptionCount: members.length, countries: [{ country: "美国", flag: "🇺🇸", count: Math.max(1, Math.floor(totalNodes / 2)) }, { country: "日本", flag: "🇯🇵", count: Math.max(1, totalNodes - Math.floor(totalNodes / 2)) }], members },
            health: { level: "healthy", label: "备用就绪", reason: `${totalNodes} 节点 · 备用`, activeInGateway: Boolean(comboEditor.gatewayEnabled), testedNodes: 0, totalNodes, issues: [] },
            deliveryPaths: { surge: "#demo-combo-surge", clash: "#demo-combo-clash" },
          };
          setCombos((cur) => comboEditor.id ? cur.map((c) => c.id === comboEditor.id ? { ...c, ...next } : c) : [...cur, next]);
          return { combo: next };
        }
        return comboEditor.id ? api.updateCombo(comboEditor.id, payload) : api.createCombo(payload);
      },
      comboEditor.id ? "组合订阅已更新。" : "组合订阅已创建，可直接设为网关节点源或复制交付链接。",
    );
    if (ok) {
      if (onStrategiesChanged && comboEditor.gatewayEnabled) await onStrategiesChanged();
      setComboEditor(null);
    }
  };
  const checkComboHealth = async (combo) => {
    setBusy(`combo-health-${combo.id}`); setMessage(""); setError(false);
    try {
      const result = await api.checkComboHealth(combo.id);
      if (result?.combo) {
        setCombos((cur) => cur.map((row) => row.id === combo.id ? result.combo : row));
      }
      const reason = result?.health?.reason;
      setMessage(reason ? `组合「${combo.name}」测活完成：${reason}` : `组合「${combo.name}」测活完成。`);
    } catch (caught) {
      if (DEMO_MODE) setMessage(`组合「${combo.name}」测活完成：${combo.pool?.nodeCount || 0} 节点在线`);
      else { setMessage(caught.message); setError(true); }
    } finally { setBusy(""); }
  };
  const comboGatewayToggle = async (combo, synced = false) => {
    const activating = !(synced || combo.gatewayEnabled);
    const ok = await run(
      `combo-gateway-${combo.id}`,
      () => activating ? api.activateCombo(combo.id) : api.deactivateCombo(combo.id),
      activating ? `已将组合「${combo.name}」的成员订阅同步开启到网关节点池。` : "已从网关节点池移除该组合成员订阅。",
    );
    if (ok && onStrategiesChanged) await onStrategiesChanged();
  };
  const toggleComboMember = (subId) => {
    setComboEditor((current) => {
      if (!current) return current;
      const exists = current.subscriptionIds.includes(subId);
      return {
        ...current,
        subscriptionIds: exists
          ? current.subscriptionIds.filter((id) => id !== subId)
          : [...current.subscriptionIds, subId],
      };
    });
  };
  const moveComboMember = (subId, direction) => {
    setComboEditor((current) => {
      if (!current) return current;
      const list = [...current.subscriptionIds];
      const idx = list.indexOf(subId);
      const target = direction === "up" ? idx - 1 : idx + 1;
      if (idx < 0 || target < 0 || target >= list.length) return current;
      [list[idx], list[target]] = [list[target], list[idx]];
      return { ...current, subscriptionIds: list };
    });
  };
  const fallbackSubHealth = (item) => {
    if (item.health) return item.health;
    if (item.lastError) return { level: "error", label: "刷新失败", reason: "刷新失败", activeInGateway: Boolean(item.gatewayEnabled), testedNodes: 0, totalNodes: item.nodeCount || 0, issues: ["刷新失败"] };
    if (!item.fetchedAt) return { level: "pending", label: "待拉取", reason: "尚未拉取节点", activeInGateway: Boolean(item.gatewayEnabled), testedNodes: 0, totalNodes: item.nodeCount || 0, issues: [] };
    return { level: "healthy", label: item.gatewayEnabled ? "健康" : "备用就绪", reason: `${item.nodeCount || 0} 节点`, activeInGateway: Boolean(item.gatewayEnabled), testedNodes: 0, totalNodes: item.nodeCount || 0, issues: [] };
  };
  const delayTone = (ms) => ms == null ? "unavailable" : ms < 350 ? "good" : ms < 1000 ? "fair" : "slow";
  const items = data.subscriptions || [];
  const g94 = data.g94;
  const gatewayActiveItems = items.filter(item => item.gatewayEnabled);
  const gatewayActiveIdSet = new Set(data.gatewayPool?.subscriptionIds || gatewayActiveItems.map(item => item.id));
  const gatewayPool = data.gatewayPool || (gatewayActiveItems.length >= 2 ? {
    active: true,
    multi: true,
    subscriptionIds: gatewayActiveItems.map(item => item.id),
    members: gatewayActiveItems.map(item => ({ id: item.id, name: item.name, nodeCount: item.nodeCount || 0 })),
    nodeCount: gatewayActiveItems.reduce((sum, item) => sum + (item.nodeCount || 0), 0),
    countries: [],
    deliveryPaths: null,
  } : null);
  const showGatewayPoolBanner = Boolean(gatewayPool?.multi || gatewayActiveItems.length >= 2);
  const healthyCount = data.summary?.healthyCount ?? items.filter(item => fallbackSubHealth(item).level === "healthy").length;
  const issueCount = (data.summary?.degradedCount ?? 0) + (data.summary?.errorCount ?? 0)
    || items.filter(item => ["degraded", "error"].includes(fallbackSubHealth(item).level)).length;
  const nowSec = Date.now() / 1000;
  return <div className="page-content subscriptions-page">
    <div className="subscriptions-hero"><h2>订阅与节点来源</h2><div className="subscription-hero-actions">{user?.role === "admin" && <button className="filter-button" disabled={Boolean(busy)} onClick={openG94Settings}><WifiHigh weight="bold" /> G94 接入</button>}{user?.role === "admin" && <button className="filter-button" disabled={Boolean(busy)} onClick={openAISettings}><Lightning weight="fill" /> AI 模型</button>}<button className="filter-button" disabled={Boolean(busy) || !items.length} onClick={() => setComboEditor({ name: "", subscriptionIds: items.slice(0, 2).map(s => s.id), prefixMode: "provider" })}><Stack weight="bold" /> 新建组合订阅</button><button className="primary-button" onClick={() => setEditor({ name: "", url: "", interval: 21600, enabled: true, urlRepeatable: false })}><Plus weight="bold" /> 添加订阅</button></div></div>
    {message && <div className={`inline-message ${error ? "is-error" : ""}`}>{error ? <WarningCircle /> : <CheckCircle />}{message}</div>}
    {user?.role === "admin" && (g94?.enabled || g94?.runtime?.mantleRunning || g94?.runtime?.nexusdRunning) && <section className={`subscription-ai-strip has-action ${g94?.runtime?.mantleRunning ? "configured" : ""}`}><span className="subscription-ai-icon"><WifiHigh weight="bold" /></span><div><strong>G94 Nexus 专线桥接</strong><b>{g94?.runtime?.mantleRunning ? `Mantle 运行中 · ${g94.mantleNodeCount} 条专线` : !g94?.gatewayActive ? `已休眠（当前非网关源） · ${g94?.mantleNodeCount || 0} 条专线` : `Mantle 未运行 · ${g94?.mantleNodeCount || 0} 条专线`}{g94?.tunnelEnabled && g94?.gatewayActive ? ` · 隧道 ${g94?.runtime?.tunnelState === "connected" ? "已连接" : g94?.runtime?.nexusdRunning ? "连接中" : "未启动"}` : ""}</b></div><p>{g94?.lastError ? `最近错误：${g94.lastError}` : !g94?.gatewayActive ? "已切换至其他订阅，mantle-core 与 nexusd 隧道已自动停止，无后台网络活动。" : "官方 mantle-core 本地 SOCKS5 专线桥接与独立控制器同步。"}</p><button type="button" className="filter-button" disabled={Boolean(busy)} onClick={() => run("g94-sync", () => api.syncG94(), "G94 节点与内核状态已同步。")}><ArrowClockwise className={busy === "g94-sync" ? "spinning" : ""} /> 同步</button></section>}
    <section className={`subscription-ai-strip ${data.ai?.configured ? "configured" : ""}`}><span className="subscription-ai-icon"><Lightning weight="fill" /></span><div><strong>节点过滤助手</strong><b>{data.ai?.configured ? `${data.ai.providerLabel} · ${data.ai.model}` : "等待管理员配置模型"}</b></div><p>AI 只接收节点名称与协议，不会收到服务器、密码或订阅地址。</p></section>
    <div className="subscription-stats"><div><span>订阅来源</span><strong>{data.summary?.count ?? 0}</strong></div><div><span>可用节点库存</span><strong>{data.summary?.nodes ?? 0}</strong></div><div><span>健康状态</span><strong className="subscription-stats-health">{healthyCount} 正常{issueCount > 0 && <em className="has-issue"> · {issueCount} 异常</em>}</strong></div><div><span>网关活动源</span><strong>{data.summary?.gateway || "未设置"}</strong></div></div>
    <section className="panel subscription-panel">
      <div className="subscription-panel-head"><div><h3>订阅列表</h3><p>支持同时开启多个订阅混合进网关节点池；节点会自动添加 [订阅名] 前缀并按地区聚合。</p></div><button className="filter-button" disabled={Boolean(busy)} onClick={() => run("all", async () => { for (const item of items.filter(row => row.enabled)) await api.refreshSubscription(item.id); }, "所有已启用订阅均已刷新。") }><ArrowClockwise /> 刷新全部</button></div>
      {showGatewayPoolBanner && (
        <div className="gateway-pool-banner" role="region" aria-label="网关混合节点池">
          <div className="gateway-pool-main">
            <div className="gateway-pool-head">
              <strong><Stack weight="fill" /> 网关混合节点池</strong>
              <span className="gateway-pool-badge">{gatewayPool.members?.length || gatewayActiveItems.length} 个订阅 · 共 {gatewayPool.nodeCount ?? 0} 个节点</span>
            </div>
            <div className="gateway-pool-chips">
              {(gatewayPool.members || []).map((member) => (
                <span key={member.id} className="combo-member-chip">{member.name} <small>{member.nodeCount}</small></span>
              ))}
              {(gatewayPool.countries || []).slice(0, 8).map((c) => (
                <span key={c.country} className="combo-country-pill">{c.flag} {c.country} <b>{c.count}</b></span>
              ))}
              {(gatewayPool.countries?.length || 0) > 8 && (
                <span className="combo-country-pill muted">+{gatewayPool.countries.length - 8} 地区</span>
              )}
            </div>
          </div>
          {user?.role === "admin" && (
            <div className="gateway-pool-side">
              <div className="gateway-pool-actions">
                <button
                  type="button"
                  className={`filter-button ${busy === "gateway-pool-health" ? "is-busy" : ""}`}
                  disabled={Boolean(busy)}
                  onClick={probeGatewayPool}
                >
                  {busy === "gateway-pool-health" ? <CircleNotch className="spinning" weight="bold" /> : <Pulse weight="bold" />}
                  <span>{busy === "gateway-pool-health" ? "测活中" : "全部测活"}</span>
                </button>
                {gatewayPool.deliveryPaths && (
                  <button
                    type="button"
                    className="filter-button"
                    disabled={Boolean(busy)}
                    onClick={() => {
                      if (confirm("轮换网关混合节点池的交付链接？旧链接将立即失效。")) {
                        run("gateway-pool-rotate", () => api.rotateGatewayPoolToken(), "混合节点池交付链接已轮换。");
                      }
                    }}
                  >
                    <LinkSimple /> 轮换链接
                  </button>
                )}
              </div>
              {gatewayPool.deliveryPaths && (
                <div className="gateway-pool-deliveries" aria-label="网关混合节点池配置链接">
                  <div className="subscription-delivery"><AppleLogo weight="fill" /><span>Surge 混合配置</span><button title="复制 Surge 混合配置链接" onClick={() => copyGatewayPoolDelivery(gatewayPool, "surge")}><Copy /></button><a title="打开 Surge 混合配置" href={gatewayPool.deliveryPaths.surge} target="_blank" rel="noreferrer"><DownloadSimple /></a></div>
                  <div className="subscription-delivery"><FileCode weight="fill" /><span>Clash / Mihomo</span><button title="复制 Clash/Mihomo 混合配置链接" onClick={() => copyGatewayPoolDelivery(gatewayPool, "clash")}><Copy /></button><a title="打开 Clash/Mihomo 混合配置" href={gatewayPool.deliveryPaths.clash} target="_blank" rel="noreferrer"><DownloadSimple /></a></div>
                </div>
              )}
            </div>
          )}
        </div>
      )}
      {items.length ? <div className="subscription-list">{items.map(item => {
        const used = Number(item.usage?.upload || 0) + Number(item.usage?.download || 0);
        const total = Number(item.usage?.total || 0);
        const percent = total ? Math.min(100, used / total * 100) : 0;
        const quotaState = total > 0 ? (percent >= 98 ? "is-danger" : percent >= 85 ? "is-warn" : "") : "";
        const expire = Number(item.usage?.expire || 0);
        const expireState = expire > 0 ? (expire <= nowSec ? "is-danger" : expire - nowSec <= 7 * 86400 ? "is-warn" : "") : "";
        const health = fallbackSubHealth(item);
        const healthIconClass = health.level === "error" ? "failed" : health.level;
        const HealthIcon = health.level === "error" ? XCircle : health.level === "degraded" ? WarningCircle : health.level === "healthy" ? CheckCircle : CloudArrowDown;
        const availPct = health.testedNodes > 0 ? Math.round((health.aliveNodes / health.testedNodes) * 100) : 0;
        const availTone = health.testedNodes > 0 ? (health.aliveNodes === 0 ? "is-error" : availPct < 70 ? "is-degraded" : "is-healthy") : "";
        const extraIssues = (health.issues || []).filter(issue => !(item.lastError && issue === "刷新失败"));
        return <article className={`subscription-card ${item.gatewayEnabled ? "is-gateway" : ""} ${openMenu?.id === item.id ? "menu-open" : ""}`} key={item.id}>
          <div className="subscription-source"><span className={`subscription-health ${healthIconClass}`} title={health.reason}><HealthIcon weight="fill" /></span><div><div className="subscription-title"><h3>{item.name}</h3><em className={`sub-health-pill is-${health.level}`} title={health.reason}><i />{health.label}</em>{item.gatewayEnabled && <b>网关节点源</b>}{!item.urlRepeatable && item.fetchedAt && <em className="subscription-onetime-badge">一次性</em>}{item.filterPreview?.excluded > 0 && <em className="subscription-filter-badge">{item.filterSource === "ai" ? "AI 过滤" : "已过滤"} {item.filterPreview.excluded}</em>}{user?.role === "admin" && item.owner !== user.username && <em>{item.owner}</em>}</div><p>{item.maskedUrl}</p><div className="subscription-node-count"><HardDrives /><strong>{item.nodeCount || 0}</strong><span>{item.rawNodeCount > item.nodeCount ? `/ ${item.rawNodeCount} 个节点` : "个节点"}</span>{health.activeInGateway && health.testedNodes > 0 ? <span className={`sub-liveness ${availTone}`} title={health.checkedAt ? `检测于 ${shanghaiTime(health.checkedAt)}` : ""}><i className="sub-liveness-bar"><u style={{ width: `${availPct}%` }} /></i><b>{health.aliveNodes}/{health.testedNodes} 可用</b>{health.medianDelayMs != null && <em className={`sub-delay-chip ${delayTone(health.medianDelayMs)}`}>{health.medianDelayMs} ms</em>}</span> : health.activeInGateway ? <span className="sub-liveness-muted">待测活</span> : item.fetchedAt ? <span className="sub-liveness-muted">备用</span> : null}</div></div></div>
          <div className={`subscription-quota ${quotaState}`}><div className="subscription-quota-value"><strong>{total ? bytes(used) : "—"}</strong><span>{total ? `已用 / ${bytes(total)}` : "来源未提供配额"}</span></div><i><u style={{ width: `${percent}%` }} /></i>{total > 0 && <b>{percent.toFixed(1)}%</b>}<div className="subscription-lifecycle"><span><b>到期时间</b><time className={expireState}>{expire ? shanghaiTime(expire) : "未提供"}</time></span><span><b>更新时间</b><time>{item.lastError ? "刷新失败" : shanghaiTime(item.fetchedAt)}</time></span></div></div>
          <div className="subscription-card-actions">
            <div className="subscription-card-toolbar">
              {user?.role === "admin" ? <button className={`subscription-gateway-status ${item.gatewayEnabled ? "active" : ""}`} disabled={Boolean(busy) || (!item.gatewayEnabled && !item.nodeCount)} onClick={() => run(`gateway-${item.id}`, () => item.gatewayEnabled ? api.deactivateSubscription(item.id) : api.activateSubscription(item.id), item.gatewayEnabled ? (gatewayActiveItems.length > 1 ? `已将「${item.name}」移出网关混合节点池。` : "已停用订阅覆盖，网关恢复基础节点配置。") : (gatewayActiveItems.length >= 1 ? `已将「${item.name}」加入网关混合节点池，并已热重载。` : "订阅已成为网关节点源，并已热重载。")) }><span />{item.gatewayEnabled ? (gatewayActiveItems.length >= 2 ? "节点池中" : "网关使用中") : "用于网关"}</button> : <span className={`subscription-gateway-status ${item.gatewayEnabled ? "active" : ""}`}><span />{item.gatewayEnabled ? (gatewayActiveItems.length >= 2 ? "节点池中" : "网关使用中") : "个人订阅"}</span>}
              {(health.activeInGateway || item.gatewayEnabled) && <button type="button" className={`filter-button sub-probe-btn ${busy === `health-${item.id}` ? "is-busy" : ""}`} disabled={Boolean(busy)} onClick={() => checkSubHealth(item)} title="探测该订阅在网关中的实时节点可用性">{busy === `health-${item.id}` ? <CircleNotch className="spinning" weight="bold" /> : <Pulse weight="bold" />}<span>{busy === `health-${item.id}` ? "测活中" : "测活"}</span></button>}
              <div className="subscription-menu">
                <button className="subscription-menu-trigger" aria-label={`管理 ${item.name}`} aria-expanded={openMenu?.id === item.id} onClick={event => { event.stopPropagation(); const anchor = event.currentTarget; setOpenMenu(current => current?.id === item.id ? null : { id: item.id, anchor }); }}><DotsThreeVertical weight="bold" /></button>
                {openMenu?.id === item.id && <SubscriptionMenuPopover anchor={openMenu.anchor}>
                  {(health.activeInGateway || item.gatewayEnabled) && <button role="menuitem" disabled={Boolean(busy)} onClick={() => { setOpenMenu(null); checkSubHealth(item); }}><Pulse />节点测活</button>}
                  <button role="menuitem" disabled={Boolean(busy)} onClick={() => { setOpenMenu(null); run(item.id, () => api.refreshSubscription(item.id), "订阅已刷新；节点库存与状态已更新。"); }}><ArrowClockwise className={busy === item.id ? "spinning" : ""} />立即刷新</button>
                  <button role="menuitem" disabled={Boolean(busy)} onClick={() => openFilter(item)}><Funnel />节点过滤</button>
                  <button role="menuitem" disabled={Boolean(busy)} onClick={() => { setOpenMenu(null); setEditor({ id: item.id, name: item.name, url: "", interval: item.interval, enabled: item.enabled, urlRepeatable: item.urlRepeatable }); }}><PencilSimple />编辑订阅</button>
                  <button role="menuitem" disabled={Boolean(busy)} onClick={() => { setOpenMenu(null); if (confirm(`轮换「${item.name}」的交付链接？旧链接会立即失效。`)) run(`rotate-${item.id}`, () => api.rotateSubscriptionToken(item.id), "交付链接已轮换，旧链接已失效。"); }}><LinkSimple />轮换交付链接</button>
                  <button role="menuitem" className="danger" disabled={Boolean(busy)} onClick={() => { setOpenMenu(null); if (confirm(`删除订阅「${item.name}」？交付地址将立即失效。`)) run(`delete-${item.id}`, () => api.deleteSubscription(item.id), "订阅已删除。"); }}><Trash />删除订阅</button>
                </SubscriptionMenuPopover>}
              </div>
            </div>
            <div className="subscription-deliveries" aria-label={`${item.name} 配置链接`}>
              <div className="subscription-delivery"><AppleLogo weight="fill" /><span>Surge 配置</span><button title="复制 Surge 配置链接" onClick={() => copyDelivery(item, "surge")}><Copy /></button><a title="打开 Surge 配置" href={item.deliveryPaths?.surge} target="_blank" rel="noreferrer"><DownloadSimple /></a></div>
              <div className="subscription-delivery"><FileCode weight="fill" /><span>Clash / Mihomo</span><button title="复制 Clash/Mihomo 配置链接" onClick={() => copyDelivery(item, "clash")}><Copy /></button><a title="打开 Clash/Mihomo 配置" href={item.deliveryPaths?.clash} target="_blank" rel="noreferrer"><DownloadSimple /></a></div>
            </div>
          </div>
          {item.lastError && <div className="subscription-error"><WarningCircle />{item.lastError}</div>}
          {!item.lastError && health.level === "error" && extraIssues.length > 0 && <div className="subscription-error"><XCircle />{extraIssues.join(" · ")}</div>}
          {health.level === "degraded" && extraIssues.length > 0 && <div className="subscription-warning"><WarningCircle />{extraIssues.join(" · ")}</div>}
        </article>;
      })}</div> : <div className="subscription-empty"><CloudArrowDown /><h3>还没有订阅</h3><p>添加节点来源后，可定时刷新、生成隔离交付地址；管理员还可以把它设为网关节点源。</p><button className="primary-button" onClick={() => setEditor({ name: "", url: "", interval: 21600, enabled: true })}>添加第一个订阅</button></div>}
    </section>
    <section className="panel combo-panel">
      <div className="combo-panel-head">
        <div>
          <h3>组合订阅 <span className="rules-count-badge">{combos.length}</span></h3>
          <p>合并多个订阅的已过滤节点池，自动按国家汇入「智能 / 最佳 / 均衡」策略组，并生成独立交付链接。</p>
        </div>
        <button
          type="button"
          className="filter-button"
          disabled={Boolean(busy) || !items.length}
          onClick={() => setComboEditor({ name: "", subscriptionIds: items.slice(0, 2).map(s => s.id), prefixMode: "provider" })}
        >
          <Plus weight="bold" /> 新建组合
        </button>
      </div>
      {combos.length ? (
        <div className="combo-list">
          {combos.map((combo) => {
            const comboMemberIds = combo.subscriptionIds || [];
            const comboSynced = comboMemberIds.length > 0 && comboMemberIds.length === gatewayActiveIdSet.size && comboMemberIds.every((id) => gatewayActiveIdSet.has(id));
            const isGatewayActive = comboSynced || Boolean(combo.gatewayEnabled);
            const health = combo.health || { level: combo.pool?.nodeCount ? "healthy" : "error", label: isGatewayActive ? "健康" : "备用就绪", reason: `${combo.pool?.nodeCount || 0} 节点`, activeInGateway: isGatewayActive, testedNodes: 0, totalNodes: combo.pool?.nodeCount || 0, issues: [] };
            const availPct = health.testedNodes > 0 ? Math.round((health.aliveNodes / health.testedNodes) * 100) : 0;
            const availTone = health.testedNodes > 0 ? (health.aliveNodes === 0 ? "is-error" : availPct < 70 ? "is-degraded" : "is-healthy") : "";
            const menuKey = `combo:${combo.id}`;
            const probing = busy === `combo-health-${combo.id}`;
            return (
              <article className={`combo-card ${isGatewayActive ? "is-gateway" : ""}`} key={combo.id}>
                <div className="combo-card-top">
                  <div className="combo-card-main">
                    <div className="combo-title">
                      <h3>{combo.name}</h3>
                      <em className={`sub-health-pill is-${health.level}`} title={health.reason}><i />{health.label}</em>
                      {isGatewayActive && <b>已同步网关</b>}
                      <em>{combo.prefixMode === "auto" ? "冲突时加前缀" : "来源前缀"}</em>
                      {user?.role === "admin" && combo.owner && combo.owner !== user.username && <em>{combo.owner}</em>}
                    </div>
                    <div className="combo-members-row">
                      {(combo.pool?.members || []).map((member) => (
                        <span key={member.id} className={`combo-member-chip ${member.missing ? "is-missing" : ""}`}>
                          {member.name} <small>{member.missing ? "已删除" : `${member.nodeCount}`}</small>
                        </span>
                      ))}
                    </div>
                    <div className="combo-meta">
                      <span><HardDrives /><strong>{combo.pool?.nodeCount ?? 0}</strong> 个合并节点</span>
                      {health.activeInGateway && health.testedNodes > 0 ? (
                        <span className={`sub-liveness ${availTone}`}>
                          <i className="sub-liveness-bar"><u style={{ width: `${availPct}%` }} /></i>
                          <b>{health.aliveNodes}/{health.testedNodes} 可用</b>
                          {health.medianDelayMs != null && <em className={`sub-delay-chip ${delayTone(health.medianDelayMs)}`}>{health.medianDelayMs} ms</em>}
                        </span>
                      ) : null}
                      <div className="combo-country-chips">
                        {(combo.pool?.countries || []).slice(0, 8).map((c) => (
                          <span key={c.country} className="combo-country-pill">{c.flag} {c.country} <b>{c.count}</b></span>
                        ))}
                        {(combo.pool?.countries?.length || 0) > 8 && (
                          <span className="combo-country-pill muted">+{combo.pool.countries.length - 8} 地区</span>
                        )}
                      </div>
                    </div>
                  </div>

                  <div className="subscription-card-actions combo-card-actions">
                    <div className="subscription-card-toolbar">
                      {user?.role === "admin" ? (
                        <button
                          type="button"
                          className={`subscription-gateway-status ${isGatewayActive ? "active" : ""}`}
                          disabled={Boolean(busy) || (!isGatewayActive && !combo.pool?.nodeCount)}
                          onClick={() => comboGatewayToggle(combo, comboSynced)}
                        >
                          <span />{isGatewayActive ? "已同步网关" : "应用到网关"}
                        </button>
                      ) : (
                        <span className={`subscription-gateway-status ${isGatewayActive ? "active" : ""}`}>
                          <span />{isGatewayActive ? "已同步网关" : "个人组合"}
                        </span>
                      )}
                      {combo.gatewayEnabled && (
                        <button
                          type="button"
                          className={`filter-button sub-probe-btn ${probing ? "is-busy" : ""}`}
                          disabled={Boolean(busy)}
                          onClick={() => checkComboHealth(combo)}
                          title="探测该组合在网关中的实时节点可用性"
                        >
                          {probing ? <CircleNotch className="spinning" weight="bold" /> : <Pulse weight="bold" />}
                          <span>{probing ? "测活中" : "测活"}</span>
                        </button>
                      )}
                      <div className="subscription-menu">
                        <button
                          type="button"
                          className="subscription-menu-trigger"
                          aria-label={`管理组合 ${combo.name}`}
                          aria-expanded={openMenu?.id === menuKey}
                          onClick={(event) => {
                            event.stopPropagation();
                            const anchor = event.currentTarget;
                            setOpenMenu((current) => current?.id === menuKey ? null : { id: menuKey, anchor });
                          }}
                        >
                          <DotsThreeVertical weight="bold" />
                        </button>
                        {openMenu?.id === menuKey && (
                          <SubscriptionMenuPopover anchor={openMenu.anchor}>
                            {combo.gatewayEnabled && (
                              <button role="menuitem" disabled={Boolean(busy)} onClick={() => { setOpenMenu(null); checkComboHealth(combo); }}>
                                <Pulse />节点测活
                              </button>
                            )}
                            <button
                              role="menuitem"
                              disabled={Boolean(busy)}
                              onClick={() => {
                                setOpenMenu(null);
                                run(
                                  `combo-refresh-${combo.id}`,
                                  () => api.refreshCombo(combo.id),
                                  (res) => res.errors?.length ? `已刷新 ${res.refreshed} 个成员，${res.errors.length} 个失败。` : `已刷新 ${res.refreshed} 个可重复成员订阅（跳过 ${res.skipped} 个一次性/已停用）。`,
                                );
                              }}
                            >
                              <ArrowClockwise />刷新成员订阅
                            </button>
                            <button
                              role="menuitem"
                              disabled={Boolean(busy)}
                              onClick={() => {
                                setOpenMenu(null);
                                setComboEditor({
                                  id: combo.id,
                                  name: combo.name,
                                  subscriptionIds: [...(combo.subscriptionIds || [])],
                                  prefixMode: combo.prefixMode || "provider",
                                  gatewayEnabled: Boolean(combo.gatewayEnabled),
                                });
                              }}
                            >
                              <PencilSimple />编辑组合
                            </button>
                            <button
                              role="menuitem"
                              disabled={Boolean(busy)}
                              onClick={() => {
                                setOpenMenu(null);
                                if (confirm(`轮换组合「${combo.name}」的交付链接？旧链接会立即失效。`)) {
                                  run(`combo-rotate-${combo.id}`, () => api.rotateComboToken(combo.id), "组合交付链接已轮换。");
                                }
                              }}
                            >
                              <LinkSimple />轮换交付链接
                            </button>
                            <button
                              role="menuitem"
                              className="danger"
                              disabled={Boolean(busy)}
                              onClick={() => {
                                setOpenMenu(null);
                                if (confirm(`删除组合「${combo.name}」？不影响原订阅，但组合交付链接将失效。`)) {
                                  run(`combo-delete-${combo.id}`, () => api.deleteCombo(combo.id), "组合订阅已删除。");
                                }
                              }}
                            >
                              <Trash />删除组合
                            </button>
                          </SubscriptionMenuPopover>
                        )}
                      </div>
                    </div>
                    <div className="subscription-deliveries" aria-label={`${combo.name} 组合配置链接`}>
                      <div className="subscription-delivery"><AppleLogo weight="fill" /><span>Surge 配置</span><button title="复制 Surge 配置链接" onClick={() => copyDelivery(combo, "surge")}><Copy /></button><a title="打开 Surge 配置" href={combo.deliveryPaths?.surge} target="_blank" rel="noreferrer"><DownloadSimple /></a></div>
                      <div className="subscription-delivery"><FileCode weight="fill" /><span>Clash / Mihomo</span><button title="复制 Clash/Mihomo 配置链接" onClick={() => copyDelivery(combo, "clash")}><Copy /></button><a title="打开 Clash/Mihomo 配置" href={combo.deliveryPaths?.clash} target="_blank" rel="noreferrer"><DownloadSimple /></a></div>
                    </div>
                  </div>
                </div>
                {combo.lastError && <div className="subscription-error"><WarningCircle />{combo.lastError}</div>}
              </article>
            );
          })}
        </div>
      ) : (
        <div className="combo-empty">
          <Stack />
          <span>尚未创建组合订阅；可将多家机场合并为一个节点池，直接交给智能选路与客户端交付。</span>
        </div>
      )}
    </section>
    {comboEditor && <div className="modal-backdrop" onMouseDown={() => setComboEditor(null)}><form className="user-modal subscription-modal" role="dialog" aria-modal="true" aria-labelledby="combo-editor-title" onMouseDown={event => event.stopPropagation()} onSubmit={saveCombo}>
      <div className="modal-heading"><div><span className="eyebrow">组合订阅</span><h3 id="combo-editor-title">{comboEditor.id ? "编辑组合订阅" : "新建组合订阅"}</h3></div><button type="button" aria-label="关闭组合编辑器" onClick={() => setComboEditor(null)}><X /></button></div>
      <label>组合名称<input required autoFocus value={comboEditor.name} onChange={event => setComboEditor({ ...comboEditor, name: event.target.value })} placeholder="例如 主力混合节点池" /></label>
      <div className="combo-picker-section">
        <div className="combo-picker-head">
          <span>选择成员订阅（已选 {comboEditor.subscriptionIds.length} 个 · 预计 {comboEditor.subscriptionIds.reduce((sum, sid) => sum + (items.find(s => s.id === sid)?.nodeCount || 0), 0)} 个节点）</span>
        </div>
        <div className="combo-subscription-picker">
          {items.map((sub) => {
            const selectedIdx = comboEditor.subscriptionIds.indexOf(sub.id);
            const checked = selectedIdx >= 0;
            return (
              <div className={`combo-pick-row ${checked ? "is-selected" : ""}`} key={sub.id}>
                <label className="combo-pick-main">
                  <input type="checkbox" checked={checked} onChange={() => toggleComboMember(sub.id)} />
                  <span>{sub.name}</span>
                  <small>{sub.nodeCount || 0} 节点</small>
                </label>
                {checked && comboEditor.subscriptionIds.length > 1 && (
                  <span className="combo-pick-order">
                    <b>#{selectedIdx + 1}</b>
                    <button type="button" disabled={selectedIdx === 0} title="上移" onClick={() => moveComboMember(sub.id, "up")}><ArrowUp /></button>
                    <button type="button" disabled={selectedIdx === comboEditor.subscriptionIds.length - 1} title="下移" onClick={() => moveComboMember(sub.id, "down")}><ArrowDown /></button>
                  </span>
                )}
              </div>
            );
          })}
        </div>
      </div>
      <label className="subscription-link-type">
        节点命名方式
        <span className="subscription-link-toggle">
          <button type="button" className={comboEditor.prefixMode !== "auto" ? "active" : ""} onClick={() => setComboEditor({ ...comboEditor, prefixMode: "provider" })}>添加来源前缀（推荐）</button>
          <button type="button" className={comboEditor.prefixMode === "auto" ? "active" : ""} onClick={() => setComboEditor({ ...comboEditor, prefixMode: "auto" })}>仅重名时加前缀</button>
        </span>
      </label>
      <p className="subscription-onetime-hint">保留国旗前缀以确保地区分类与同城锚定准确；激活后各地区智能 / 最佳 / 均衡组将自动纳入全部合并节点。</p>
      <button className="primary-button modal-submit" disabled={Boolean(busy) || !comboEditor.subscriptionIds.length}>{busy ? "正在保存…" : comboEditor.id ? "保存组合" : "创建组合"}</button>
    </form></div>}
    {editor && <div className="modal-backdrop" onMouseDown={() => setEditor(null)}><form className="user-modal subscription-modal" role="dialog" aria-modal="true" aria-labelledby="subscription-editor-title" onMouseDown={event => event.stopPropagation()} onSubmit={save}><div className="modal-heading"><div><span className="eyebrow">节点来源</span><h3 id="subscription-editor-title">{editor.id ? "编辑订阅" : "添加订阅"}</h3></div><button type="button" aria-label="关闭订阅编辑器" onClick={() => setEditor(null)}><X /></button></div><label>名称<input required autoFocus value={editor.name} onChange={event => setEditor({ ...editor, name: event.target.value })} placeholder="例如 Example Provider" /></label><label>订阅地址<input required={!editor.id} type="url" value={editor.url} onChange={event => setEditor({ ...editor, url: event.target.value })} placeholder={editor.id ? "留空表示保留当前地址" : "https://example.com/subscribe"} /><small>地址视为凭据保存，不会在列表或 API 响应中明文返回。</small></label><label className="subscription-link-type">链接类型<span className="subscription-link-toggle"><button type="button" className={!editor.urlRepeatable ? "active" : ""} onClick={() => setEditor({ ...editor, urlRepeatable: false, enabled: true })}>一次性</button><button type="button" className={editor.urlRepeatable ? "active" : ""} onClick={() => setEditor({ ...editor, urlRepeatable: true })}>可重复</button></span></label>{editor.urlRepeatable ? <div className="modal-fields"><label>刷新周期<select value={editor.interval} onChange={event => setEditor({ ...editor, interval: Number(event.target.value) })}><option value={3600}>1 小时</option><option value={21600}>6 小时</option><option value={43200}>12 小时</option><option value={86400}>24 小时</option><option value={604800}>7 天</option></select></label><label className="subscription-enabled">自动刷新<span><input type="checkbox" checked={editor.enabled} onChange={event => setEditor({ ...editor, enabled: event.target.checked })} />启用</span></label></div> : <p className="subscription-onetime-hint">一次性链接：导入时拉取一次，之后不自动刷新；更新节点请重新获取订阅链接后再次导入。</p>}<button className="primary-button modal-submit" disabled={Boolean(busy)}>{busy ? "正在保存与解析…" : "保存订阅"}</button></form></div>}
    {filterEditor && <div className="modal-backdrop" onMouseDown={() => !filterEditor.aiBusy && setFilterEditor(null)}><form className="user-modal subscription-filter-modal" role="dialog" aria-modal="true" aria-labelledby="filter-editor-title" onMouseDown={event => event.stopPropagation()} onSubmit={saveFilter}>
      <div className="modal-heading"><div><span className="eyebrow">节点过滤</span><h3 id="filter-editor-title">{filterEditor.name}</h3></div><button type="button" aria-label="关闭节点过滤" disabled={filterEditor.aiBusy} onClick={() => setFilterEditor(null)}><X /></button></div>
      <div className="filter-preview-grid"><span><small>原始节点</small><strong>{filterEditor.preview?.total ?? 0}</strong></span><span><small>保留</small><strong>{filterEditor.preview?.kept ?? 0}</strong></span><span><small>排除</small><strong>{filterEditor.preview?.excluded ?? 0}</strong></span><span><small>改名</small><strong>{filterEditor.preview?.renamed ?? 0}</strong></span></div>
      <section className="ai-filter-assistant"><div><Lightning weight="fill" /><span><strong>AI 自动识别</strong><b>{data.ai?.configured ? `${data.ai.providerLabel} · ${data.ai.model}` : "模型尚未配置"}</b></span></div><textarea value={filterEditor.instruction} onChange={event => setFilterEditor({ ...filterEditor, instruction: event.target.value })} placeholder="可选：例如保留家宽节点，排除倍率大于 2 的节点" /><button type="button" disabled={!data.ai?.configured || filterEditor.aiBusy} onClick={analyzeFilter}>{filterEditor.aiBusy ? "正在分析节点…" : "生成过滤建议"}</button></section>
      {filterEditor.analysis?.reason && <div className="ai-filter-result"><strong>{Math.round(Number(filterEditor.analysis.confidence || 0) * 100)}% 置信度</strong><span>{filterEditor.analysis.reason}</span></div>}
      <div className="filter-form-grid"><label>包含正则<input autoFocus value={filterEditor.includeRegex} onChange={event => setFilterEditor({ ...filterEditor, includeRegex: event.target.value, source: "manual", analysis: {} })} placeholder="留空表示保留所有地区节点" /></label><label>排除正则<input value={filterEditor.excludeRegex} onChange={event => setFilterEditor({ ...filterEditor, excludeRegex: event.target.value, source: "manual", analysis: {} })} placeholder="剩余流量|到期|官网" /></label></div>
      <label>排除关键词<textarea value={filterEditor.excludeKeywords} onChange={event => setFilterEditor({ ...filterEditor, excludeKeywords: event.target.value, source: "manual", analysis: {} })} placeholder={"每行一个，例如：\n套餐\n流量重置"} /></label>
      <label>节点改名规则<textarea value={filterEditor.renameRules} onChange={event => setFilterEditor({ ...filterEditor, renameRules: event.target.value, source: "manual", analysis: {} })} placeholder={"每行一条：正则 => 替换内容\nHong Kong => 香港\nUSA Seattle => 美国西雅图"} /></label>
      {filterEditor.previewError && <div className="filter-preview-error"><WarningCircle />{filterEditor.previewError}</div>}
      {filterEditor.preview?.excludedPreview?.length > 0 && <div className="filter-node-preview"><span>将排除</span>{filterEditor.preview.excludedPreview.map(name => <code key={name}>{name}</code>)}</div>}
      {filterEditor.preview?.renamedPreview?.length > 0 && <div className="filter-node-preview renamed"><span>将改名</span>{filterEditor.preview.renamedPreview.map((item, index) => <code key={`${item.from}-${index}`}>{item.from} → {item.to}</code>)}</div>}
      <button className="primary-button modal-submit" disabled={Boolean(busy) || filterEditor.aiBusy || filterEditor.previewBusy || Boolean(filterEditor.previewError)}>{busy ? "正在应用…" : "保存并应用"}</button>
    </form></div>}
    {aiEditor && <div className="modal-backdrop" onMouseDown={() => setAiEditor(null)}><form className="user-modal ai-settings-modal" role="dialog" aria-modal="true" aria-labelledby="ai-editor-title" onMouseDown={event => event.stopPropagation()} onSubmit={saveAISettings}>
      <div className="modal-heading"><div><span className="eyebrow">全局配置</span><h3 id="ai-editor-title">AI 模型</h3></div><button type="button" aria-label="关闭 AI 设置" onClick={() => setAiEditor(null)}><X /></button></div>
      <div className="ai-provider-picker"><button type="button" className={aiEditor.provider === "deepseek" ? "active" : ""} onClick={() => setAiEditor({ ...aiEditor, provider: "deepseek", model: aiEditor.provider === "deepseek" ? aiEditor.model : "deepseek-chat", apiKeyConfigured: aiEditor.originalProvider === "deepseek" && aiEditor.originalKeyConfigured, apiKey: "", clearApiKey: false })}>DeepSeek</button><button type="button" className={aiEditor.provider === "openrouter" ? "active" : ""} onClick={() => setAiEditor({ ...aiEditor, provider: "openrouter", model: aiEditor.provider === "openrouter" ? aiEditor.model : "deepseek/deepseek-chat-v3.1", apiKeyConfigured: aiEditor.originalProvider === "openrouter" && aiEditor.originalKeyConfigured, apiKey: "", clearApiKey: false })}>OpenRouter</button></div>
      <label>模型名称<input required autoFocus value={aiEditor.model} onChange={event => setAiEditor({ ...aiEditor, model: event.target.value })} placeholder={aiEditor.provider === "deepseek" ? "deepseek-chat" : "provider/model"} /></label>
      <label>API Key<input required={!aiEditor.apiKeyConfigured} type="password" autoComplete="new-password" value={aiEditor.apiKey} onChange={event => setAiEditor({ ...aiEditor, apiKey: event.target.value, clearApiKey: false })} placeholder={aiEditor.apiKeyConfigured ? "已配置；留空表示保留" : "输入此提供商的 API Key"} /></label>
      {aiEditor.apiKeyConfigured && <label className="subscription-enabled">移除现有密钥<span><input type="checkbox" checked={aiEditor.clearApiKey} onChange={event => setAiEditor({ ...aiEditor, clearApiKey: event.target.checked, apiKey: "" })} />清除</span></label>}
      <div className="ai-security-note"><ShieldCheck weight="fill" /><span>模型只接收节点名称和协议类型；密钥不会返回给浏览器。</span></div>
      <button className="primary-button modal-submit" disabled={Boolean(busy)}>{busy ? "正在保存…" : "保存模型配置"}</button>
    </form></div>}
    {g94Editor && <div className="modal-backdrop" onMouseDown={() => setG94Editor(null)}><form className="user-modal subscription-modal" role="dialog" aria-modal="true" aria-labelledby="g94-editor-title" onMouseDown={event => event.stopPropagation()} onSubmit={submitG94}>
      <div className="modal-heading"><div><span className="eyebrow">官方内核与云端接入</span><h3 id="g94-editor-title">G94 Cloud (Nexus / Mantle)</h3></div><button type="button" aria-label="关闭 G94 设置" onClick={() => setG94Editor(null)}><X /></button></div>
      <div className="ai-provider-picker">
        <button type="button" className={g94Editor.mode === "bootstrap" ? "active" : ""} onClick={() => setG94Editor({ ...g94Editor, mode: "bootstrap" })}>安装脚本一键导入</button>
        <button type="button" className={g94Editor.mode === "manage" ? "active" : ""} onClick={() => setG94Editor({ ...g94Editor, mode: "manage" })}>运行状态与参数</button>
      </div>
      {g94Editor.mode === "bootstrap" ? <>
        <label>安装脚本命令或链接<textarea required autoFocus rows={3} value={g94Editor.installScriptUrl} onChange={event => setG94Editor({ ...g94Editor, installScriptUrl: event.target.value })} placeholder={'curl -fsSL "https://www.g94cloud.com/api/nexus/manage/install.sh?token=..." | sh'} /><small>仅解析脚本中的 UUID、密钥与订阅地址，不会在宿主机执行 shell 脚本。</small></label>
        <label>订阅名称<input required value={g94Editor.name} onChange={event => setG94Editor({ ...g94Editor, name: event.target.value })} placeholder="G94 Cloud" /></label>
        <div className="modal-fields">
          <label className="subscription-enabled">云端管理隧道<span><input type="checkbox" checked={g94Editor.tunnelEnabled} onChange={event => setG94Editor({ ...g94Editor, tunnelEnabled: event.target.checked })} />启用 nexusd 隧道</span></label>
          <label className="subscription-enabled">网关节点源<span><input type="checkbox" checked={g94Editor.activateGateway} onChange={event => setG94Editor({ ...g94Editor, activateGateway: event.target.checked })} />导入后立即启用</span></label>
        </div>
        <button className="primary-button modal-submit" disabled={Boolean(busy)}>{busy ? "正在拉取内核与节点…" : "解析并接入 G94"}</button>
      </> : <>
        <div className="filter-preview-grid">
          <span><small>Mantle 内核</small><strong>{g94Editor.status?.runtime?.mantleRunning ? `运行中 (PID ${g94Editor.status.runtime.mantlePid})` : "未运行"}</strong></span>
          <span><small>专线节点</small><strong>{g94Editor.status?.mantleNodeCount ?? 0}</strong></span>
          <span><small>云端隧道</small><strong>{g94Editor.status?.runtime?.tunnelState || "stopped"}</strong></span>
          <span><small>控制器同步</small><strong>{g94Editor.status?.runtime?.secretRegistered ? "已注册" : "待同步"}</strong></span>
        </div>
        <div className="modal-fields">
          <label className="subscription-enabled">启用 G94 接入<span><input type="checkbox" checked={g94Editor.enabled} onChange={event => setG94Editor({ ...g94Editor, enabled: event.target.checked })} />启用</span></label>
          <label className="subscription-enabled">启用云端隧道<span><input type="checkbox" checked={g94Editor.tunnelEnabled} onChange={event => setG94Editor({ ...g94Editor, tunnelEnabled: event.target.checked })} />启用</span></label>
        </div>
        <label>Nexus UUID<input value={g94Editor.nexusUuid} onChange={event => setG94Editor({ ...g94Editor, nexusUuid: event.target.value })} placeholder="1e14ece3-..." /></label>
        <label>Nexus Secret<input type="password" autoComplete="new-password" value={g94Editor.nexusSecret} onChange={event => setG94Editor({ ...g94Editor, nexusSecret: event.target.value })} placeholder={g94Editor.status?.secretConfigured ? "已配置；留空表示保留" : "g94-nexus-..."} /></label>
        <div className="modal-fields">
          <label>API 地址<input type="url" value={g94Editor.apiBaseUrl} onChange={event => setG94Editor({ ...g94Editor, apiBaseUrl: event.target.value })} /></label>
          <label>隧道网关<input value={g94Editor.gatewayUrl} onChange={event => setG94Editor({ ...g94Editor, gatewayUrl: event.target.value })} /></label>
        </div>
        {g94Editor.status?.mantleNodes?.length > 0 && <div className="filter-node-preview"><span>本地 SOCKS5 专线端口</span>{g94Editor.status.mantleNodes.map(node => <code key={node.name}>{node.name} → 127.0.0.1:{node.localPort}</code>)}</div>}
        <button className="primary-button modal-submit" disabled={Boolean(busy)}>{busy ? "正在保存…" : "保存 G94 配置"}</button>
      </>}
    </form></div>}
  </div>;
}

const normalizePage = value => {
  const current = value === "system" ? "users" : value;
  return pageDefinition(current) ? current : "dashboard";
};

export function App() {
  const [page, setPage] = useState(() => normalizePage(new URLSearchParams(location.search).get("page")));
  const [collapsed, setCollapsed] = useState(false);
  const [theme, setTheme] = useState(() => localStorage.getItem("egresscope-theme") || localStorage.getItem("ssslab-theme") || "system");
  const [dashboard, setDashboard] = useState(DEMO_MODE ? demoDashboard : null);
  const [strategies, setStrategies] = useState(DEMO_MODE ? demoStrategies : { primary: [], secondary: [], secondaryCount: 0 });
  const [device, setDevice] = useState(null);
  const [auth, setAuth] = useState({ checked: false, required: false, user: null });
  const [login, setLogin] = useState({ loading: false, error: "" });
  const [passwordDialog, setPasswordDialog] = useState(false);
  const [backendError, setBackendError] = useState("");
  const [checkingHealth, setCheckingHealth] = useState(false);
  const [commandOpen, setCommandOpen] = useState(false);

  useEffect(() => {
    const dark = theme === "dark" || (theme === "system" && matchMedia("(prefers-color-scheme: dark)").matches);
    document.documentElement.dataset.theme = dark ? "dark" : "light";
    localStorage.setItem("egresscope-theme", theme);
  }, [theme]);

  useEffect(() => {
    let mounted = true;
    api.session().then((result) => {
      if (!mounted) return;
      setAuth({ checked: true, required: result.required, user: result.user });
    }).catch((error) => {
      if (DEMO_MODE) setAuth({ checked: true, required: false, user: { username: "demo", role: "admin" } });
      else { setBackendError(error.message); setAuth({ checked: true, required: true, user: null }); }
    });
    return () => { mounted = false; };
  }, []);

  useEffect(() => {
    const onUnauthorized = () => {
      setBackendError("");
      setLogin({ loading: false, error: "会话已过期，请重新登录" });
      setAuth((current) => (current.required && current.user ? { checked: true, required: true, user: null } : current));
    };
    addEventListener("egresscope:unauthorized", onUnauthorized);
    return () => removeEventListener("egresscope:unauthorized", onUnauthorized);
  }, []);

  useEffect(() => {
    if (!auth.checked || (auth.required && !auth.user)) return undefined;
    const load = async () => {
      try {
        setDashboard(await api.dashboard());
        setBackendError("");
      } catch (error) { if (!DEMO_MODE) setBackendError(error.message); }
      if (auth.user?.role === "admin") {
        try { setStrategies(await api.strategies()); }
        catch { /* Keep the last strategy snapshot while the gateway retries. */ }
      }
    };
    load();
    return subscribeLive((payload) => { setDashboard((current) => ({ ...(current || {}), ...payload })); setBackendError(""); }, (error) => { if (!DEMO_MODE) setBackendError(error.message); });
  }, [auth]);

  const selectDevice = async (selected) => {
    try { setDevice(await api.device(selected.ip)); }
    catch (error) { if (DEMO_MODE) setDevice({ ...demoDevice, ...selected }); else setBackendError(error.message); }
  };

  const doLogin = async (username, password) => {
    setLogin({ loading: true, error: "" });
    try {
      const result = await api.login(username, password);
      setAuth({ checked: true, required: true, user: result.user });
      setLogin({ loading: false, error: "" });
    } catch (error) { setLogin({ loading: false, error: error.message || "登录失败" }); }
  };

  const doLogout = async () => {
    try { await api.logout(); } catch (error) { if (!DEMO_MODE) setBackendError(error.message); }
    if (auth.required) setAuth({ checked: true, required: true, user: null });
  };

  const refreshStrategies = async (payload) => {
    if (payload) { setStrategies(payload); return; }
    try { setStrategies(await api.strategies()); }
    catch { /* Keep the last strategy snapshot; the caller already reported the selection result. */ }
  };

  const checkGatewayHealth = async () => {
    setCheckingHealth(true);
    try {
      const result = await api.checkGatewayHealth();
      const nextHealth = result?.health;
      if (nextHealth) {
        setDashboard((current) => current ? { ...current, status: { ...current.status, health: nextHealth } } : current);
      }
      return nextHealth;
    } catch (error) {
      if (DEMO_MODE) {
        const refreshed = {
          ...(dashboard?.status?.health || demoDashboard.status.health),
          checkedAt: Math.floor(Date.now() / 1000),
          probing: false,
        };
        setDashboard((current) => current ? { ...current, status: { ...current.status, health: refreshed } } : current);
        return refreshed;
      }
      setBackendError(error.message);
      return null;
    } finally {
      setCheckingHealth(false);
    }
  };
  const visiblePage = canOpenPage(page, auth.user) ? page : "dashboard";
  const title = device ? "设备分析" : PAGE_TITLES[visiblePage];
  const navigatePage = (next, section) => {
    const target = canOpenPage(normalizePage(next), auth.user) ? normalizePage(next) : "dashboard";
    const url = new URL(location.href);
    if (url.searchParams.get("page") !== target || Boolean(section) !== url.searchParams.has("section")) {
      url.searchParams.set("page", target);
      if (section) url.searchParams.set("section", section);
      else url.searchParams.delete("section");
      history.pushState(null, "", url);
    }
    setDevice(null);
    setPage(target);
  };

  useEffect(() => {
    const url = new URL(location.href);
    url.searchParams.set("page", visiblePage);
    history.replaceState(null, "", url);
  }, [visiblePage]);

  useEffect(() => {
    const restoreRoute = () => {
      setDevice(null);
      setPage(normalizePage(new URLSearchParams(location.search).get("page")));
    };
    addEventListener("popstate", restoreRoute);
    return () => removeEventListener("popstate", restoreRoute);
  }, []);

  if (!auth.checked) return <main className="login-screen" />;
  if (backendError && !auth.user && !login.error) return <ServiceUnavailable message={backendError} retry={() => location.reload()} />;
  if (auth.required && !auth.user) return <LoginScreen onLogin={doLogin} {...login} />;
  if (!dashboard) {
    if (backendError) return <ServiceUnavailable message={backendError} retry={() => location.reload()} />;
    return <main className="login-screen"><div className="boot-loading" role="status">正在加载</div></main>;
  }

  return (
    <div className="app-shell">
      <Sidebar page={visiblePage} setPage={navigatePage} collapsed={collapsed} setCollapsed={setCollapsed} online={dashboard.status.online} health={dashboard.status.health} onCheckHealth={checkGatewayHealth} checkingHealth={checkingHealth} theme={theme} setTheme={setTheme} onAccount={() => setPasswordDialog(true)} onLogout={doLogout} onOpenCommand={() => setCommandOpen(true)} user={auth.user} />
      <div className="main-shell">
        <Topbar title={title} online={dashboard.status.online} health={dashboard.status.health} onCheckHealth={checkGatewayHealth} checkingHealth={checkingHealth} theme={theme} setTheme={setTheme} onAccount={() => setPasswordDialog(true)} onLogout={doLogout} user={auth.user} />
        <main className="main-content">
          {backendError && <div className="inline-message is-error"><WarningCircle />数据刷新失败：{backendError}</div>}
          <PageRenderer
            page={visiblePage}
            device={device}
            devicePage={<DeviceFlow device={device} onBack={() => setDevice(null)} />}
            pages={{
              dashboard: <Dashboard data={dashboard} strategies={strategies} onDevice={selectDevice} onNavigate={navigatePage} canManage={auth.user?.role === "admin"} onCheckHealth={checkGatewayHealth} checkingHealth={checkingHealth} />,
              connections: <ConnectionsPage data={dashboard} onDevice={selectDevice} canManage={auth.user?.role === "admin"} />,
              audit: <AuditPage data={dashboard} canManage={auth.user?.role === "admin"} />,
              strategies: <StrategiesPage strategies={strategies} onChanged={refreshStrategies} canManage />,
              rules: <RulesPage canManage />,
              subscriptions: <SubscriptionsPage user={auth.user} onStrategiesChanged={refreshStrategies} />,
              gateway: <GatewayPage canManage onCheckHealth={checkGatewayHealth} checkingHealth={checkingHealth} />,
              users: <UsersPage demoMode={DEMO_MODE} />,
            }}
          />
        </main>
      </div>
      {passwordDialog && <ChangePasswordDialog username={auth.user?.username} demoMode={DEMO_MODE} onClose={() => setPasswordDialog(false)} />}
      <AppCommandPalette
        open={commandOpen}
        onOpenChange={setCommandOpen}
        user={auth.user}
        currentPage={visiblePage}
        onNavigate={navigatePage}
        theme={theme}
        setTheme={setTheme}
        onCheckHealth={checkGatewayHealth}
        onAccount={() => setPasswordDialog(true)}
        onLogout={doLogout}
      />
    </div>
  );
}
