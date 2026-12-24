import { useMemo, useState } from "react";
import {
  ArrowClockwise,
  MagnifyingGlass,
  X,
} from "@phosphor-icons/react";
import {
  Bar,
  BarChart,
  CartesianGrid,
  Cell,
  Pie,
  PieChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import { bytes, rate } from "../../lib/formatters";

const ACCESS_COLORS = {
  gateway: "#006FEE",
  proxy: "#17C964",
  unknown: "#9353D3",
};

const shanghaiDateTime = (timestamp) =>
  timestamp
    ? new Intl.DateTimeFormat("zh-CN", {
        timeZone: "Asia/Shanghai",
        year: "numeric",
        month: "2-digit",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        hour12: false,
      }).format(new Date(timestamp * 1000))
    : "—";

const runtimeDuration = (seconds = 0) => {
  const value = Math.max(0, Number(seconds) || 0);
  const days = Math.floor(value / 86400);
  const hours = Math.floor((value % 86400) / 3600);
  const minutes = Math.floor((value % 3600) / 60);
  return `${days ? `${days} 天 ` : ""}${hours} 小时 ${minutes} 分钟`;
};

const isDirectExit = (name = "") => {
  const upper = String(name).trim().toUpperCase();
  return upper === "DIRECT" || upper === "REJECT";
};

function ExitChartTooltip({ active, payload }) {
  if (!active || !payload?.length) return null;
  const row = payload[0]?.payload;
  if (!row) return null;
  return (
    <div className="runtime-chart-tooltip">
      <strong>{row.name}</strong>
      <div>
        <span>累计流量</span>
        <b>{bytes(row.total)}</b>
      </div>
      <div>
        <span>下载 / 上传</span>
        <b>
          ↓ {bytes(row.down)} · ↑ {bytes(row.up)}
        </b>
      </div>
      <div>
        <span>实时速率</span>
        <b>
          ↓ {rate(row.currentDownRate)} · ↑ {rate(row.currentUpRate)}
        </b>
      </div>
      <div>
        <span>峰值速率</span>
        <b>
          ↓ {rate(row.peakDownRate)} · ↑ {rate(row.peakUpRate)}
        </b>
      </div>
      <div>
        <span>活跃连接</span>
        <b>{row.activeConnections || 0} 条</b>
      </div>
    </div>
  );
}

function AccessTooltip({ active, payload }) {
  if (!active || !payload?.length) return null;
  const row = payload[0]?.payload;
  if (!row) return null;
  return (
    <div className="runtime-chart-tooltip">
      <strong>{row.name}</strong>
      <div>
        <span>累计流量</span>
        <b>
          {bytes(row.total)} ({row.share.toFixed(1)}%)
        </b>
      </div>
      <div>
        <span>下载 / 上传</span>
        <b>
          ↓ {bytes(row.down)} · ↑ {bytes(row.up)}
        </b>
      </div>
      <div>
        <span>实时速率</span>
        <b>
          ↓ {rate(row.currentDownRate)} · ↑ {rate(row.currentUpRate)}
        </b>
      </div>
    </div>
  );
}

export function GatewayRuntimePanel({ runtime, healthBusy, checkingHealth, onRunHealthCheck }) {
  const [chartScope, setChartScope] = useState("proxy"); // "proxy" | "all"
  const [tableFilter, setTableFilter] = useState("all"); // "active" | "proxy" | "all"
  const [sortBy, setSortBy] = useState("total"); // "total" | "rate" | "active" | "peak"
  const [query, setQuery] = useState("");
  const [showAllExits, setShowAllExits] = useState(false);
  const [expandedAccess, setExpandedAccess] = useState(() => new Set());

  const accessList = runtime?.access || [];
  const exits = runtime?.exits || [];

  const totals = useMemo(() => {
    const totalUp = accessList.reduce((sum, item) => sum + Number(item.up || 0), 0);
    const totalDown = accessList.reduce((sum, item) => sum + Number(item.down || 0), 0);
    const liveUp = accessList.reduce((sum, item) => sum + Number(item.currentUpRate || 0), 0);
    const liveDown = accessList.reduce((sum, item) => sum + Number(item.currentDownRate || 0), 0);
    const directBytes = exits
      .filter((item) => isDirectExit(item.name))
      .reduce((sum, item) => sum + Number(item.total || 0), 0);
    const proxyBytes = exits
      .filter((item) => !isDirectExit(item.name))
      .reduce((sum, item) => sum + Number(item.total || 0), 0);
    const exitSum = directBytes + proxyBytes;
    const totalConns = exits.reduce((sum, item) => sum + Number(item.activeConnections || 0), 0);
    return {
      total: Number(runtime?.total || totalUp + totalDown),
      up: totalUp,
      down: totalDown,
      liveUp,
      liveDown,
      directBytes,
      proxyBytes,
      directPct: exitSum > 0 ? (directBytes / exitSum) * 100 : 0,
      proxyPct: exitSum > 0 ? (proxyBytes / exitSum) * 100 : 0,
      upPct: totalUp + totalDown > 0 ? (totalUp / (totalUp + totalDown)) * 100 : 0,
      downPct: totalUp + totalDown > 0 ? (totalDown / (totalUp + totalDown)) * 100 : 0,
      totalConns,
    };
  }, [accessList, exits, runtime?.total]);

  const accessChartData = useMemo(() => {
    const sum = accessList.reduce((acc, item) => acc + Number(item.total || 0), 0);
    return accessList.map((item) => ({
      ...item,
      color: ACCESS_COLORS[item.id] || "#64748b",
      share: sum > 0 ? (Number(item.total || 0) / sum) * 100 : 0,
    }));
  }, [accessList]);

  const proxyExits = useMemo(() => exits.filter((item) => !isDirectExit(item.name)), [exits]);
  const activeExitsList = useMemo(
    () => exits.filter((item) => Number(item.activeConnections || 0) > 0 || Number(item.currentUpRate || 0) + Number(item.currentDownRate || 0) > 0),
    [exits],
  );

  const effectiveChartScope = chartScope === "proxy" && proxyExits.length > 0 ? "proxy" : "all";

  const topExitsChart = useMemo(() => {
    const source = effectiveChartScope === "proxy" ? proxyExits : exits;
    return [...source]
      .sort((a, b) => Number(b.total || 0) - Number(a.total || 0))
      .slice(0, 10)
      .map((item) => ({
        ...item,
        shortName: item.name.length > 22 ? `${item.name.slice(0, 21)}…` : item.name,
      }));
  }, [effectiveChartScope, proxyExits, exits]);

  const filteredExits = useMemo(() => {
    const q = query.trim().toLowerCase();
    let list = exits;
    if (tableFilter === "active") list = activeExitsList;
    else if (tableFilter === "proxy") list = proxyExits;
    if (q) list = list.filter((item) => String(item.name || "").toLowerCase().includes(q));
    return [...list].sort((a, b) => {
      if (sortBy === "rate") {
        return (Number(b.currentDownRate || 0) + Number(b.currentUpRate || 0)) - (Number(a.currentDownRate || 0) + Number(a.currentUpRate || 0));
      }
      if (sortBy === "active") {
        return Number(b.activeConnections || 0) - Number(a.activeConnections || 0) || Number(b.total || 0) - Number(a.total || 0);
      }
      if (sortBy === "peak") {
        return (Number(b.peakDownRate || 0) + Number(b.peakUpRate || 0)) - (Number(a.peakDownRate || 0) + Number(a.peakUpRate || 0));
      }
      return Number(b.total || 0) - Number(a.total || 0);
    });
  }, [exits, activeExitsList, proxyExits, tableFilter, sortBy, query]);

  const maxVisibleBytes = useMemo(
    () => Math.max(1, ...filteredExits.map((item) => Number(item.total || 0))),
    [filteredExits],
  );

  const visibleExits = showAllExits || query.trim() ? filteredExits : filteredExits.slice(0, 15);

  const health = runtime?.health;
  const level = health?.level || (runtime?.online ? "healthy" : runtime == null ? "pending" : "offline");
  const core = health?.checks?.core;
  const direct = health?.checks?.direct;
  const proxy = health?.checks?.proxy;
  const dotClass = (ok, ms, warnMs = 1000) =>
    ok === false ? "is-error" : ok === true ? (ms != null && ms >= warnMs ? "is-degraded" : "is-healthy") : "is-pending";

  const toggleAccessDevices = (id) => {
    setExpandedAccess((current) => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  return (
    <div className="gateway-runtime">
      <section className="panel gateway-health-strip">
        <span className={`ghp-badge is-${level}`}>
          <i />
          {health?.label || (runtime == null ? "探测中" : runtime.online ? "网关正常" : "网关离线")}
        </span>
        <div className="ghs-items">
          <div className="ghs-item">
            <span className={`ghp-dot ${dotClass(core?.ok ?? runtime?.online, null)}`} />
            <small>内核</small>
            <strong>{(core?.ok ?? runtime?.online) ? core?.version || runtime?.version || "在线" : "离线"}</strong>
          </div>
          <div className="ghs-item">
            <span className={`ghp-dot ${dotClass(direct?.ok, direct?.delayMs, 500)}`} />
            <small>直连</small>
            <strong>{direct?.ok === true ? `${direct.delayMs} ms` : direct?.ok === false ? "超时" : "待检测"}</strong>
          </div>
          <div className="ghs-item">
            <span className={`ghp-dot ${dotClass(proxy?.ok, proxy?.delayMs, 1200)}`} />
            <small>代理出口</small>
            <strong>{proxy?.ok === true ? `${proxy.delayMs} ms` : proxy?.ok === false ? "超时" : "待检测"}</strong>
            {proxy?.exitNode && <em title={proxy.exitNode}>{proxy.exitNode}</em>}
          </div>
        </div>
        <button
          type="button"
          className="filter-button"
          disabled={healthBusy || checkingHealth}
          onClick={onRunHealthCheck}
        >
          <ArrowClockwise className={healthBusy || checkingHealth ? "spinning" : ""} />
          {healthBusy || checkingHealth ? "检测中" : "立即检测"}
        </button>
      </section>

      <section className="runtime-kpi-grid">
        <article className="panel runtime-kpi-card">
          <span className="runtime-kpi-label">运行时长</span>
          <strong>{runtimeDuration(runtime?.uptimeSeconds)}</strong>
          <small>启动于 {shanghaiDateTime(runtime?.startedAt)}</small>
        </article>

        <article className="panel runtime-kpi-card">
          <span className="runtime-kpi-label">累计总流量</span>
          <strong>{bytes(totals.total)}</strong>
          <div className="runtime-dual-bar" aria-hidden="true">
            <i className="is-down" style={{ width: `${totals.downPct}%` }} />
            <i className="is-up" style={{ width: `${totals.upPct}%` }} />
          </div>
          <small className="runtime-kpi-split">
            <em className="is-down">↓ {bytes(totals.down)}</em>
            <em className="is-up">↑ {bytes(totals.up)}</em>
          </small>
        </article>

        <article className="panel runtime-kpi-card">
          <span className="runtime-kpi-label">直连 vs 代理占比</span>
          <strong>
            {totals.directPct.toFixed(1)}% <small>直连</small> · {totals.proxyPct.toFixed(1)}% <small>代理</small>
          </strong>
          <div className="runtime-dual-bar" aria-hidden="true">
            <i className="is-direct" style={{ width: `${totals.directPct}%` }} />
            <i className="is-proxy" style={{ width: `${totals.proxyPct}%` }} />
          </div>
          <small className="runtime-kpi-split">
            <span>直连 {bytes(totals.directBytes)}</span>
            <span>代理 {bytes(totals.proxyBytes)}</span>
          </small>
        </article>

        <article className="panel runtime-kpi-card">
          <span className="runtime-kpi-label">实时吞吐与活跃</span>
          <strong>
            ↓ {rate(totals.liveDown)} · ↑ {rate(totals.liveUp)}
          </strong>
          <small>
            {runtime?.activeExits ?? activeExitsList.length} 个活跃出口 · {totals.totalConns} 条连接
          </small>
        </article>
      </section>

      <div className="runtime-charts-grid">
        <section className="panel runtime-chart-card">
          <div className="runtime-card-head">
            <div>
              <h3>接入方式分布</h3>
              <p>按来源通道汇总累计流量、实时速率与峰值</p>
            </div>
            <span className={runtime?.online ? "runtime-online" : "runtime-offline"}>
              {runtime == null ? "未获取" : runtime.online ? `mihomo ${runtime.version || ""}` : "网关离线"}
            </span>
          </div>

          {accessChartData.length ? (
            <div className="runtime-access-layout">
              <div className="runtime-donut-wrap">
                <ResponsiveContainer width="100%" height={186}>
                  <PieChart>
                    <Pie
                      data={accessChartData}
                      dataKey="total"
                      nameKey="name"
                      innerRadius={52}
                      outerRadius={78}
                      paddingAngle={2}
                      stroke="none"
                      isAnimationActive={false}
                    >
                      {accessChartData.map((entry) => (
                        <Cell key={entry.id} fill={entry.color} />
                      ))}
                    </Pie>
                    <Tooltip content={<AccessTooltip />} />
                  </PieChart>
                </ResponsiveContainer>
                <div className="runtime-donut-center">
                  <small>总计</small>
                  <strong>{bytes(totals.total)}</strong>
                </div>
              </div>

              <div className="runtime-access-cards">
                {accessChartData.map((item) => {
                  const totalItem = Math.max(1, Number(item.total || 0));
                  const downShare = (Number(item.down || 0) / totalItem) * 100;
                  const upShare = (Number(item.up || 0) / totalItem) * 100;
                  const devices = item.devices || [];
                  const expanded = expandedAccess.has(item.id);
                  const shownDevices = expanded ? devices : devices.slice(0, 5);
                  return (
                    <div className="runtime-access-item" key={item.id}>
                      <div className="runtime-access-row">
                        <span className="runtime-access-name">
                          <i style={{ background: item.color }} />
                          <strong>{item.name}</strong>
                          <small>{devices.length} 台设备</small>
                        </span>
                        <span className="runtime-access-metric">
                          <b>{bytes(item.total)}</b>
                          <em>{item.share.toFixed(1)}%</em>
                        </span>
                      </div>
                      <div className="runtime-dual-bar compact" aria-hidden="true">
                        <i className="is-down" style={{ width: `${downShare}%` }} />
                        <i className="is-up" style={{ width: `${upShare}%` }} />
                      </div>
                      <div className="runtime-access-meta">
                        <span>↓ {bytes(item.down)} · ↑ {bytes(item.up)}</span>
                        <span>实时 ↓ {rate(item.currentDownRate)} · 峰值 ↓ {rate(item.peakDownRate)}</span>
                      </div>
                      {devices.length > 0 && (
                        <div className="runtime-device-chips">
                          {shownDevices.map((name) => (
                            <code key={name}>{name}</code>
                          ))}
                          {devices.length > 5 && (
                            <button
                              type="button"
                              className="runtime-chip-more"
                              onClick={() => toggleAccessDevices(item.id)}
                            >
                              {expanded ? "收起" : `+${devices.length - 5}`}
                            </button>
                          )}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            </div>
          ) : (
            <div className="empty-rules">暂无接入方式流量记录</div>
          )}
        </section>

        <section className="panel runtime-chart-card">
          <div className="runtime-card-head">
            <div>
              <h3>出口流量 Top 10</h3>
              <p>
                {effectiveChartScope === "proxy"
                  ? "排除 DIRECT，清晰对比各代理节点上传与下载负载"
                  : "包含 DIRECT 直连与全部代理出口"}
              </p>
            </div>
            <div className="runtime-scope-toggle" role="group" aria-label="出口图表范围">
              <button
                type="button"
                className={effectiveChartScope === "proxy" ? "active" : ""}
                disabled={!proxyExits.length}
                onClick={() => setChartScope("proxy")}
              >
                仅代理节点
              </button>
              <button
                type="button"
                className={effectiveChartScope === "all" ? "active" : ""}
                onClick={() => setChartScope("all")}
              >
                全部出口
              </button>
            </div>
          </div>

          {topExitsChart.length ? (
            <>
              <div className="runtime-bar-legend">
                <span>
                  <i className="is-down" /> 下载
                </span>
                <span>
                  <i className="is-up" /> 上传
                </span>
              </div>
              <div className="runtime-bar-chart" style={{ height: Math.max(220, topExitsChart.length * 32 + 28) }}>
                <ResponsiveContainer width="100%" height="100%">
                  <BarChart
                    data={topExitsChart}
                    layout="vertical"
                    margin={{ top: 4, right: 16, left: 6, bottom: 4 }}
                    barSize={14}
                  >
                    <CartesianGrid stroke="var(--grid)" horizontal={false} />
                    <XAxis
                      type="number"
                      tickFormatter={bytes}
                      tickLine={false}
                      axisLine={false}
                      fontSize={11}
                    />
                    <YAxis
                      type="category"
                      dataKey="shortName"
                      width={142}
                      tickLine={false}
                      axisLine={false}
                      fontSize={11.5}
                    />
                    <Tooltip content={<ExitChartTooltip />} cursor={{ fill: "var(--surface-hover)" }} />
                    <Bar dataKey="down" name="下载" stackId="exit" fill="#006FEE" isAnimationActive={false} />
                    <Bar dataKey="up" name="上传" stackId="exit" fill="#7828C8" radius={[0, 4, 4, 0]} isAnimationActive={false} />
                  </BarChart>
                </ResponsiveContainer>
              </div>
            </>
          ) : (
            <div className="empty-rules">暂无出口流量记录</div>
          )}
        </section>
      </div>

      <section className="panel runtime-explorer-panel">
        <div className="runtime-explorer-toolbar">
          <div className="runtime-explorer-left">
            <h3>出口节点明细</h3>
            <div className="rules-status-pills" role="group" aria-label="出口筛选">
              <button
                type="button"
                className={tableFilter === "active" ? "active" : ""}
                onClick={() => setTableFilter("active")}
              >
                活跃出口 ({activeExitsList.length})
              </button>
              <button
                type="button"
                className={tableFilter === "proxy" ? "active" : ""}
                onClick={() => setTableFilter("proxy")}
              >
                代理节点 ({proxyExits.length})
              </button>
              <button
                type="button"
                className={tableFilter === "all" ? "active" : ""}
                onClick={() => setTableFilter("all")}
              >
                全部 ({exits.length})
              </button>
            </div>
          </div>

          <div className="runtime-explorer-right">
            <label className="search-box runtime-exit-search">
              <MagnifyingGlass />
              <input
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                placeholder="筛选出口节点…"
              />
              {query && (
                <button type="button" aria-label="清除筛选" onClick={() => setQuery("")}>
                  <X />
                </button>
              )}
            </label>
            <select
              aria-label="排序方式"
              className="runtime-sort-select"
              value={sortBy}
              onChange={(event) => setSortBy(event.target.value)}
            >
              <option value="total">按累计流量</option>
              <option value="rate">按实时速率</option>
              <option value="active">按活跃连接</option>
              <option value="peak">按峰值速率</option>
            </select>
          </div>
        </div>

        <div className="runtime-table-head">
          <span>出口节点与占比</span>
          <span>活跃连接</span>
          <span>实时速率</span>
          <span>峰值速率</span>
          <span>累计流量（↓ / ↑）</span>
        </div>

        {visibleExits.length ? (
          <>
            <div className="runtime-table-body">
              {visibleExits.map((item) => {
                const active = Number(item.activeConnections || 0) > 0;
                const relWidth = Math.max(2, (Number(item.total || 0) / maxVisibleBytes) * 100);
                const totalItem = Math.max(1, Number(item.total || 0));
                const downPct = (Number(item.down || 0) / totalItem) * 100;
                const upPct = (Number(item.up || 0) / totalItem) * 100;
                return (
                  <div className={`runtime-table-row ${active ? "is-active" : ""}`} key={item.name}>
                    <div className="runtime-exit-identity">
                      <div className="runtime-exit-name-line">
                        <span className={`runtime-live-dot ${active ? "is-on" : ""}`} />
                        <strong title={item.name}>{item.name}</strong>
                        {isDirectExit(item.name) && <em className="runtime-direct-tag">直连</em>}
                      </div>
                      <div className="runtime-rel-bar-track" aria-hidden="true">
                        <div className="runtime-rel-bar-fill" style={{ width: `${relWidth}%` }}>
                          <i className="is-down" style={{ width: `${downPct}%` }} />
                          <i className="is-up" style={{ width: `${upPct}%` }} />
                        </div>
                      </div>
                    </div>

                    <span className={`runtime-conn-badge ${active ? "is-on" : ""}`}>
                      {item.activeConnections || 0} 条
                    </span>

                    <span className="runtime-rate-cell">
                      {Number(item.currentDownRate || 0) + Number(item.currentUpRate || 0) > 0
                        ? `↓ ${rate(item.currentDownRate)} · ↑ ${rate(item.currentUpRate)}`
                        : "—"}
                    </span>

                    <span className="runtime-rate-cell muted">
                      ↓ {rate(item.peakDownRate)} · ↑ {rate(item.peakUpRate)}
                    </span>

                    <span className="runtime-total-cell">
                      <b>{bytes(item.total)}</b>
                      <small>
                        ↓ {bytes(item.down)} · ↑ {bytes(item.up)}
                      </small>
                    </span>
                  </div>
                );
              })}
            </div>

            {filteredExits.length > 15 && !query.trim() && (
              <div className="runtime-table-footer">
                <button
                  type="button"
                  className="filter-button"
                  onClick={() => setShowAllExits((current) => !current)}
                >
                  {showAllExits ? "收起至前 15 个出口" : `展开全部 ${filteredExits.length} 个出口`}
                </button>
              </div>
            )}
          </>
        ) : (
          <div className="empty-rules">没有符合条件的出口记录</div>
        )}
      </section>
    </div>
  );
}
