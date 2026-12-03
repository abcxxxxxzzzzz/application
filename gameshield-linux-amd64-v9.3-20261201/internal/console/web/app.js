/* GameShield 控制台前端 */
const API = location.origin;
let TOKEN = localStorage.getItem('gs_token') || '';
let EDIT_RULE_ID = null;
let CURRENT_USER = '';

// 在途请求去重: 相同 path 的 GET 未返回时复用同一个 Promise,
// 避免切页 + 定时器同时触发导致同一接口并发两次。
const INFLIGHT = new Map();

async function api(path, opts = {}) {
  const method = (opts.method || 'GET').toUpperCase();
  const key = method + ' ' + path;
  if (method === 'GET' && INFLIGHT.has(key)) return INFLIGHT.get(key);

  const p = (async () => {
    const headers = { 'Content-Type': 'application/json', ...(opts.headers || {}) };
    if (TOKEN) headers['Authorization'] = 'Bearer ' + TOKEN;
    // 15s 超时: 控制台卡死时不要一直挂着, 也避免刷新被上一个请求堵住
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), 15000);
    let res;
    try {
      res = await fetch(API + path, { ...opts, headers, signal: ctrl.signal });
    } catch (e) {
      if (e.name === 'AbortError') throw new Error('请求超时，请检查控制台服务是否正常');
      throw new Error('网络不可达');
    } finally { clearTimeout(timer); }

    if (res.status === 401 && TOKEN) { doLogout(); throw new Error('登录已过期'); }
    const body = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(body.message || ('请求失败 ' + res.status));
    return body.data;
  })();

  if (method === 'GET') {
    INFLIGHT.set(key, p);
    p.finally(() => INFLIGHT.delete(key));
  }
  return p;
}

async function doLogin() {
  const btn = document.getElementById('login-btn'); btn.disabled = true;
  try {
    const data = await api('/api/auth/login', { method: 'POST', body: JSON.stringify({
      username: document.getElementById('login-user').value.trim(),
      password: document.getElementById('login-pass').value }) });
    TOKEN = data.token; localStorage.setItem('gs_token', TOKEN); enterMain();
  } catch (e) {
    const el = document.getElementById('login-err');
    el.textContent = e.message === 'Unauthorized' ? '用户名或密码错误' : e.message;
    el.classList.remove('hidden');
  } finally { btn.disabled = false; }
}
function doLogout() { TOKEN = ''; CURRENT_USER = ''; INFLIGHT.clear();
  localStorage.removeItem('gs_token');
  document.getElementById('main-view').classList.add('hidden');
  document.getElementById('login-view').classList.remove('hidden'); }
async function enterMain() {
  document.getElementById('login-view').classList.add('hidden');
  document.getElementById('main-view').classList.remove('hidden');
  loadCurrentUser();
  loadDashboard(); loadAppFilter();
}
async function loadCurrentUser() {
  try {
    const u = await api('/api/auth/me');
    CURRENT_USER = (u && u.username) || '';
    const el = document.getElementById('cur-user');
    if (el) el.textContent = CURRENT_USER ? ('👤 ' + CURRENT_USER) : '';
  } catch (e) { /* 顶栏账号只做展示, 失败不影响业务 */ }
}

let CURRENT_VIEW = 'dashboard';
// 每个视图的加载函数; 切页只调当前视图, 不再连点所有接口
const VIEW_LOADERS = {
  dashboard: () => loadDashboard(),
  apps: () => { loadApps(); loadLineGroups(); },
  rules: () => loadRules(),
  nodes: () => loadNodes(),
  ga: () => loadGAEndpoints(),
  policies: () => loadPolicies(),
  monitor: () => loadMonitorView(),
  logs: () => loadLogs(),
  'api-logs': () => loadAPILogs(),
  security: () => loadSecurity(),
  alerts: () => loadAlerts(),
};
function switchView(name) {
  if (CURRENT_VIEW === name) return;   // 重复点同一个页签不再拉一次
  CURRENT_VIEW = name;
  document.querySelectorAll('.tab').forEach(t => t.classList.toggle('active', t.dataset.view === name));
  document.querySelectorAll('.view').forEach(v => v.classList.add('hidden'));
  document.getElementById('view-' + name).classList.remove('hidden');
  const fn = VIEW_LOADERS[name];
  if (fn) fn();
}
let toastTimer;
function toast(msg, isError = false) {
  const el = document.getElementById('toast'); el.textContent = msg;
  el.className = 'toast' + (isError ? ' error' : ''); clearTimeout(toastTimer);
  toastTimer = setTimeout(() => el.classList.add('hidden'), 3500);
}
function esc(s) { const d = document.createElement('div'); d.textContent = s ?? ''; return d.innerHTML; }
function fmtBytes(n) { if (!n) return '0 B'; const u=['B','KB','MB','GB','TB']; let i=0;
  while (n>=1024 && i<u.length-1) { n/=1024; i++; } return n.toFixed(n<10?1:0)+' '+u[i]; }
function mask(s) { return s ? s.slice(0,8)+'••••••••' : ''; }
function copyText(t) {
  if (t === undefined || t === null) { toast('没有可复制的内容', true); return; }
  const text = String(t);
  // navigator.clipboard 仅在 HTTPS / localhost 安全上下文可用, HTTP 局域网访问时为 undefined
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(text).then(() => toast('已复制到剪贴板'))
      .catch(() => fallbackCopy(text));
  } else {
    fallbackCopy(text);
  }
}
function fallbackCopy(text) {
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed'; ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(ta);
    toast(ok ? '已复制到剪贴板' : '复制失败，请手动选择文本', !ok);
  } catch (e) { toast('复制失败，请手动选择文本', true); }
}
function openModal(id) {
  if (id === 'modal-rule') { EDIT_RULE_ID=null; document.getElementById('rule-modal-title').textContent='新建转发规则'; fillAppSelect(); }
  if (id === 'modal-ga') { fillNodeSelect(); resetPortRows(); }
  if (id === 'modal-node') { fillNodeGroupSelect(); syncNodeRoleByArea(); }
  if (id === 'modal-country') initCountryPicker();
  if (id === 'modal-app') fillAppGroupSelect();
  document.getElementById(id).classList.remove('hidden');
}
async function fillNodeGroupSelect() {
  try {
    const groups = await api('/api/line-groups') || [];
    const sel = document.getElementById('node-group');
    sel.innerHTML = '<option value="">自动归入「默认-大区」（无需手动管理）</option>' +
      groups.map(g =>
        `<option value="${esc(g.name)}">${esc(g.name)}${g.app_id?'（已绑定 APP）':'（空闲）'}</option>`).join('');
  } catch(e) { toast(e.message, true); }
}
function closeModal(id) { document.getElementById(id).classList.add('hidden'); }

// ---------------- 大盘 ----------------
// 防重入: 上一次刷新没返回前不再发起新的一轮,
// 否则接口变慢时会越积越多, 表现就是「切一下页就狂刷」。
let DASH_BUSY = false;
async function loadDashboard() {
  if (DASH_BUSY) return;
  DASH_BUSY = true;
  try {
    const [apps, rules, nodes, stats, logStats, evStats] = await Promise.all([
      api('/api/apps'), api('/api/rules'), api('/api/nodes'),
      api('/api/monitor/stats?minutes=10'), api('/api/logs/stats?minutes=10'),
      api('/api/monitor/events/stats?minutes=60').catch(() => null)]);
    document.getElementById('st-apps').textContent = (apps||[]).length;
    document.getElementById('st-rules').textContent = (rules||[]).length;
    document.getElementById('st-nodes').textContent = (nodes||[]).filter(n=>n.alive).length + '/' + (nodes||[]).length;
    let blocked = 0; const names = Object.fromEntries((apps||[]).map(a=>[a.id,a.name]));
    document.querySelector('#tbl-stats tbody').innerHTML = (stats||[]).map(s => {
      blocked += s.blocked||0;
      return `<tr><td>${esc(names[s.app_id]||('#'+s.app_id))}</td><td>${s.new_conns||0}</td><td>${s.peak_conns||0}</td>
      <td>${fmtBytes(s.bytes_in)}</td><td>${fmtBytes(s.bytes_out)}</td><td>${s.blocked||0}</td><td>${esc(s.last_ts)}</td></tr>`;
    }).join('') || '<tr><td colspan="7" style="color:var(--text-2)">暂无上报数据 (节点启动后自动生成)</td></tr>';
    document.getElementById('st-blocked').textContent = blocked;
    if (logStats) {
      document.getElementById('st-req-total').textContent = logStats.total||0;
      document.getElementById('st-req-reject').textContent = logStats.rejected||0;
      document.getElementById('st-req-country').textContent = logStats.country_denied||0;
      document.getElementById('st-req-cc').textContent = logStats.cc_denied||0;
    }
    if (evStats) {
      const set = (id, v) => { const el = document.getElementById(id); if (el) el.textContent = v; };
      set('st-ev-total', evStats.total || 0);
      set('st-ev-hour', evStats.last_hour || 0);
      set('st-ev-ips', evStats.unique_ips || 0);
      set('st-ev-top', (evStats.by_type && evStats.by_type[0]) ? evStats.by_type[0].key : '-');
      const body = document.querySelector('#tbl-ev-type tbody');
      if (body) {
        const total = (evStats.by_type||[]).reduce((a,b)=>a+b.count,0) || 1;
        body.innerHTML = (evStats.by_type||[]).map(b => `
          <tr><td><span class="badge reason">${esc(EVENT_LABEL[b.key]||b.key)}</span></td>
          <td>${b.count}</td>
          <td><div class="bar"><i style="width:${Math.round(b.count/total*100)}%"></i></div></td></tr>`).join('')
          || '<tr><td colspan="3" style="color:var(--text-2)">近 1 小时无安全事件</td></tr>';
      }
      const ipBody = document.querySelector('#tbl-ev-ip tbody');
      if (ipBody) {
        ipBody.innerHTML = (evStats.top_ips||[]).map(x => `
          <tr><td class="mono">${esc(x.key)}</td><td>${x.count}</td>
          <td><button class="btn ghost sm" onclick="addBlacklistQuick('${esc(x.key)}')">加入黑名单</button></td></tr>`).join('')
          || '<tr><td colspan="3" style="color:var(--text-2)">近 1 小时无来源 IP 记录</td></tr>';
      }
    }
  } catch (e) { toast(e.message, true); }
  finally { DASH_BUSY = false; }
}

// ---------------- APP ----------------
async function loadApps() {
  try {
    const [apps, groups] = await Promise.all([api('/api/apps'), api('/api/line-groups')]);
    const byApp = {};
    (groups||[]).forEach(g => { if (g.app_id) byApp[g.app_id] = g; });
    document.querySelector('#tbl-apps tbody').innerHTML = (apps||[]).map(a => {
      const g = byApp[a.id];
      const groupCell = g
        ? `<b>${esc(g.name)}</b>${g.province?' <span class="badge">'+esc(g.province)+'</span>':''}`
        : '<span class="badge off">未绑定</span>';
      const nodeCell = g
        ? `${g.node_count} ${g.alive_count > 0
            ? `<span style="color:var(--text-2)">(在线 ${g.alive_count})</span>`
            : `<span class="badge off" title="组内没有健康节点: 节点未归到该组, 或节点心跳超时/状态非 online。调度会下发 0 个节点, 见 OPS.md 9.3">在线 0</span>`}`
        : '-';
      return `<tr><td>${a.id}</td><td>${esc(a.name)}</td><td class="mono">${esc(a.app_key)}</td>
      <td class="mono" style="cursor:pointer" onclick="copyText('${esc(a.app_secret)}')">${esc(mask(a.app_secret))}</td>
      <td>${groupCell}</td><td>${nodeCell}</td>
      <td>${a.bandwidth_quota_mbps} Mbps</td><td>${a.qps_quota}</td>
      <td><span class="badge ${a.status==='active'?'on':'off'}">${a.status==='active'?'运行中':'已停用'}</span></td>
      <td><button class="btn ghost sm" onclick="openBindGroup(${a.id})">绑定线路组</button>
      <button class="btn ghost sm" onclick="rotateSecret(${a.id})">轮换密钥</button>
      <button class="btn ghost sm" onclick="toggleApp(${a.id},'${a.status==='active'?'suspended':'active'}')">${a.status==='active'?'停用':'启用'}</button>
      <button class="btn danger sm" onclick="deleteApp(${a.id})">删除</button></td></tr>`;
    }).join('') || '<tr><td colspan="10" style="color:var(--text-2)">暂无租户</td></tr>';
  } catch (e) { toast(e.message, true); }
}
let GROUP_CACHE = [];
let EDIT_GROUP_ID = 0;
async function loadLineGroups() {
  try {
    const [groups, apps] = await Promise.all([api('/api/line-groups'), api('/api/apps')]);
    GROUP_CACHE = groups || [];
    const names = Object.fromEntries((apps||[]).map(a=>[a.id,a.name]));
    document.getElementById('group-grid').innerHTML = GROUP_CACHE.map(g => `
      <div class="group-card">
        <div class="gc-title">
          <span class="gc-name">${esc(g.name)}</span>
          ${g.app_id ? `<span class="badge on">${esc(names[g.app_id]||('#'+g.app_id))}</span>` : '<span class="badge muted">空闲</span>'}
        </div>
        <div class="gc-meta">
          <div>大区：<b>${esc(g.area||'多区域')}</b></div>
          <div>节点：<b>${g.node_count}</b>（在线 ${g.alive_count}）</div>
          <div>主用 GA：<b>${esc(g.ga_name||'未配置')}</b></div>
          <div>备用节点：<b>${esc(g.backup_name||'组内备用')}</b></div>
        </div>
        <div class="gc-actions">
          <button class="btn ghost sm" onclick="openGroupRoute(${g.id})">配置线路</button>
          <button class="btn ghost sm" onclick="openGroupForm(${g.id})">编辑</button>
          ${g.app_id ? `<button class="btn ghost sm" onclick="unbindGroup(${g.app_id})">解绑</button>` : ''}
          <button class="btn danger sm" onclick="deleteGroup(${g.id})">删除</button>
        </div>
      </div>`).join('') || '<div class="hint">暂无线路组，点击右上角「新建线路组」创建</div>';
  } catch(e) { toast(e.message, true); }
}
function openGroupForm(id) {
  EDIT_GROUP_ID = id || 0;
  const g = GROUP_CACHE.find(x => x.id === id) || {};
  document.getElementById('group-modal-title').textContent = id ? ('编辑线路组 ' + (g.name||'')) : '新建线路组';
  document.getElementById('group-name').value = g.name || '';
  document.getElementById('group-name').disabled = !!id; // 组名是节点归属键, 编辑时不允许改名
  document.getElementById('group-area').value = g.area || '';
  document.getElementById('group-desc').value = g.description || '';
  document.getElementById('modal-group').classList.remove('hidden');
}
async function submitGroupForm() {
  const name = document.getElementById('group-name').value.trim();
  const payload = { name, area: document.getElementById('group-area').value,
    description: document.getElementById('group-desc').value.trim() };
  if (!name) { toast('请填写线路组名称', true); return; }
  try {
    if (EDIT_GROUP_ID) await api(`/api/line-groups/${EDIT_GROUP_ID}`, { method:'PUT', body: JSON.stringify(payload) });
    else await api('/api/line-groups', { method:'POST', body: JSON.stringify(payload) });
    closeModal('modal-group'); toast('线路组已保存'); loadLineGroups();
  } catch(e) { toast(e.message, true); }
}
async function deleteGroup(id) {
  const g = GROUP_CACHE.find(x => x.id === id) || {};
  if (!confirm(`确认删除线路组「${g.name||id}」？组内节点会保留但失去归属。`)) return;
  try {
    await api(`/api/line-groups/${id}`, { method:'DELETE' });
    toast('已删除'); loadLineGroups(); loadNodes();
  } catch(e) { toast(e.message, true); }
}
let GROUP_ROUTE_ID = 0;
async function openGroupRoute(id) {
  GROUP_ROUTE_ID = id;
  try {
    const [groups, gas, nodes] = await Promise.all([
      api('/api/line-groups'), api('/api/ga/endpoints'), api('/api/nodes')]);
    const g = (groups||[]).find(x => x.id === id);
    if (!g) { toast('线路组不存在', true); return; }
    document.getElementById('group-route-name').textContent = g.name;
    document.getElementById('group-ga-select').innerHTML =
      '<option value="0">不使用 GA（仅直连 SDK 节点）</option>' +
      (gas||[]).map(x => `<option value="${x.id}" ${g.ga_endpoint_id===x.id?'selected':''}>#${x.id} ${esc(x.name)} — ${esc(x.public_ip)}${x.backend_alive?'':'（后端离线）'}</option>`).join('');
    document.getElementById('group-backup-select').innerHTML =
      '<option value="0">不指定（使用组内 role=backup 的节点）</option>' +
      (nodes||[]).filter(n => n.node_group === g.name || n.node_role === 'backup').map(n =>
        `<option value="${n.id}" ${g.backup_node_id===n.id?'selected':''}>#${n.id} ${esc(n.name)} — ${esc(n.public_ip)} (${esc(n.area||'-')})</option>`).join('');
    document.getElementById('modal-group-route').classList.remove('hidden');
  } catch(e) { toast(e.message, true); }
}
async function submitGroupRoute() {
  const ga = +document.getElementById('group-ga-select').value || 0;
  const backup = +document.getElementById('group-backup-select').value || 0;
  try {
    await api(`/api/line-groups/${GROUP_ROUTE_ID}/route`, { method:'POST',
      body: JSON.stringify({ ga_endpoint_id: ga, backup_node_id: backup }) });
    closeModal('modal-group-route'); toast('线路已更新'); loadLineGroups();
  } catch(e) { toast(e.message, true); }
}
// 路由决策预览
async function openRoutePreview() {
  try {
    const apps = await api('/api/apps') || [];
    document.getElementById('preview-app').innerHTML =
      '<option value="0">不指定（全集群兜底）</option>' +
      apps.map(a => `<option value="${a.id}">#${a.id} ${esc(a.name)}</option>`).join('');
    document.getElementById('preview-result').innerHTML = '';
    document.getElementById('modal-route-preview').classList.remove('hidden');
  } catch(e) { toast(e.message, true); }
}
async function runRoutePreview() {
  const appID = +document.getElementById('preview-app').value || 0;
  const input = document.getElementById('preview-ip').value.trim();
  const isIP = /^\d+\.\d+\.\d+\.\d+$/.test(input);
  const qs = new URLSearchParams({ app_id: appID });
  if (input) { if (isIP) qs.set('ip', input); else qs.set('province', input); }
  try {
    const p = await api('/api/schedule/preview?' + qs.toString());
    const rows = (p.nodes||[]).map(r => {
      const n = r.node || {};
      const entry = r.via_ga && r.ga
        ? `<span class="badge on">GA</span> ${esc(r.ga.public_ip)}`
        : `<span class="badge ${r.role==='backup'?'off':'udp'}">直连</span> ${esc(n.public_ip)}`;
      return `<tr><td>${r.priority}</td><td>${roleBadge(r.role)}</td>
        <td>${esc(n.name||'-')}</td><td>${esc(n.area||'-')}</td>
        <td class="mono">${entry}</td></tr>`;
    }).join('') || `<tr><td colspan="5" style="color:var(--text-2)">无可用节点</td></tr>`;
    const reasonBox = (!p.nodes || !p.nodes.length) && p.reason
      ? `<p class="hint" style="color:var(--danger);white-space:pre-wrap">原因：${esc(p.reason)}</p>`
      : '';
    document.getElementById('preview-result').innerHTML = `
      <p class="hint">省份 <b>${esc(p.province||'-')}</b> → 大区 <b>${esc(p.area||'-')}</b> →
        线路组 <b>${esc(p.group||'未绑定')}</b> → 策略 <b>${esc(p.strategy||'-')}</b>
        ${p.fallback?' <span class="badge off">已切备用</span>':''}</p>
      ${reasonBox}
      <table><thead><tr><th>优先级</th><th>角色</th><th>节点</th><th>大区</th><th>入口</th></tr></thead>
      <tbody>${rows}</tbody></table>`;
  } catch(e) { toast(e.message, true); }
}
let BIND_APP_ID = 0;
async function openBindGroup(appId) {
  BIND_APP_ID = appId;
  try {
    const [groups, cur] = await Promise.all([api('/api/line-groups'), api(`/api/apps/${appId}/group`)]);
    document.getElementById('bind-group-app').textContent = 'APP #' + appId;
    document.getElementById('bind-group-select').innerHTML =
      '<option value="">不绑定（使用全部健康节点）</option>' +
      (groups||[]).filter(g=>!g.app_id || g.app_id===appId).map(g =>
        `<option value="${g.id}" ${cur&&cur.id===g.id?'selected':''}>${esc(g.name)} — ${g.node_count} 个节点（在线 ${g.alive_count}）</option>`
      ).join('');
    document.getElementById('modal-bind-group').classList.remove('hidden');
  } catch(e) { toast(e.message, true); }
}
async function submitBindGroup() {
  const gid = +document.getElementById('bind-group-select').value;
  try {
    if (gid) await api(`/api/apps/${BIND_APP_ID}/group`, { method:'POST', body: JSON.stringify({group_id:gid}) });
    else await api(`/api/apps/${BIND_APP_ID}/unbind-group`, { method:'POST' });
    closeModal('modal-bind-group'); toast('线路组已更新'); loadApps(); loadLineGroups();
  } catch(e) { toast(e.message, true); }
}
async function unbindGroup(appId) {
  if (!confirm('确认解绑该 APP 的线路组?')) return;
  try { await api(`/api/apps/${appId}/unbind-group`, {method:'POST'}); toast('已解绑'); loadApps(); loadLineGroups(); }
  catch(e){ toast(e.message, true); }
}
async function createApp() {
  try {
    const groupID = +document.getElementById('app-group').value || 0;
    const app = await api('/api/apps', { method:'POST', body: JSON.stringify({
      name: document.getElementById('app-name').value.trim(),
      node_group: 'auto',
      bandwidth_quota_mbps: +document.getElementById('app-bw').value||100,
      qps_quota: +document.getElementById('app-qps').value||1000 }) });
    if (groupID) {
      await api(`/api/apps/${app.id}/group`, { method:'POST', body: JSON.stringify({group_id:groupID}) });
    }
    closeModal('modal-app'); toast('创建成功! AppKey: '+app.app_key); loadApps(); loadLineGroups(); loadAppFilter();
  } catch (e) { toast(e.message, true); }
}
async function fillAppGroupSelect() {
  try {
    const groups = await api('/api/line-groups') || [];
    document.getElementById('app-group').innerHTML =
      '<option value="">暂不绑定（之后可在列表绑定）</option>' +
      groups.filter(g=>!g.app_id).map(g =>
        `<option value="${g.id}">${esc(g.name)} — ${g.node_count} 个节点（在线 ${g.alive_count}）</option>`).join('');
  } catch(e) { toast(e.message, true); }
}
async function rotateSecret(id) {
  if (!confirm('确认轮换密钥? 旧密钥进入双密钥宽限期。')) return;
  try { const r = await api(`/api/apps/${id}/rotate`, { method:'POST' });
    if (r && r.new_secret) { copyText(r.new_secret); toast('新密钥: '+r.new_secret, false); }
    else toast('轮换成功，但响应未返回新密钥，请查看接口调用日志', true);
    loadApps(); }
  catch (e) { toast(e.message, true); }
}
async function toggleApp(id, status) {
  try { await api(`/api/apps/${id}/status`, { method:'POST', body:JSON.stringify({status}) }); loadApps(); }
  catch (e) { toast(e.message, true); }
}
async function deleteApp(id) {
  if (!confirm('⚠️ 将同时删除全部转发规则与策略, 不可恢复! 确认?')) return;
  try { await api(`/api/apps/${id}`, { method:'DELETE' }); toast('已删除'); loadApps(); loadAppFilter(); }
  catch (e) { toast(e.message, true); }
}

// ---------------- 转发规则 ----------------
async function loadRules() {
  try {
    const [rules, apps] = await Promise.all([api('/api/rules'), api('/api/apps')]);
    const names = Object.fromEntries((apps||[]).map(a=>[a.id,a.name]));
    document.querySelector('#tbl-rules tbody').innerHTML = (rules||[]).map(r => `
      <tr><td>${r.id}</td><td>${esc(names[r.app_id]||('#'+r.app_id))}</td><td class="mono">${esc(r.service_id)}</td>
      <td><span class="badge ${r.protocol}">${r.protocol.toUpperCase()}</span></td>
      <td class="mono">127.0.0.1:${r.listen_port}</td><td class="mono">${esc(r.origin_ip)}:${r.origin_port}</td>
      <td class="mono">${esc(r.passthrough_mode)}</td>
      <td><span class="badge ${r.enabled?'on':'off'}">${r.enabled?'启用':'停用'}</span></td>
      <td><button class="btn ghost sm" onclick='editRule(${JSON.stringify(r)})'>编辑</button>
      <button class="btn danger sm" onclick="deleteRule(${r.id},${r.app_id})">删除</button></td></tr>`).join('')
      || '<tr><td colspan="9" style="color:var(--text-2)">暂无规则</td></tr>';
  } catch (e) { toast(e.message, true); }
}
function fillAppSelect() {
  return api('/api/apps').then(apps => {
    document.getElementById('rule-app').innerHTML = (apps||[]).map(a=>`<option value="${a.id}">${esc(a.name)}</option>`).join('');
  });
}
async function submitRule() {
  const payload = { app_id:+document.getElementById('rule-app').value,
    service_id:document.getElementById('rule-sid').value.trim(),
    protocol:document.getElementById('rule-proto').value,
    listen_port:+document.getElementById('rule-port').value,
    origin_ip:document.getElementById('rule-ip').value.trim(),
    origin_port:+document.getElementById('rule-op').value,
    passthrough_mode:document.getElementById('rule-mode').value, enabled:true };
  try {
    if (EDIT_RULE_ID) await api(`/api/rules/${EDIT_RULE_ID}`, {method:'PUT',body:JSON.stringify(payload)});
    else await api('/api/rules', {method:'POST',body:JSON.stringify(payload)});
    closeModal('modal-rule'); toast('已保存'); loadRules();
  } catch (e) { toast(e.message, true); }
}
function editRule(r) {
  EDIT_RULE_ID=r.id; document.getElementById('rule-modal-title').textContent='编辑规则 #'+r.id;
  fillAppSelect().then(()=>document.getElementById('rule-app').value=r.app_id);
  document.getElementById('rule-sid').value=r.service_id;
  document.getElementById('rule-proto').value=r.protocol;
  document.getElementById('rule-port').value=r.listen_port;
  document.getElementById('rule-ip').value=r.origin_ip;
  document.getElementById('rule-op').value=r.origin_port;
  document.getElementById('rule-mode').value=r.passthrough_mode;
  document.getElementById('modal-rule').classList.remove('hidden');
}
async function deleteRule(id, appId) {
  if (!confirm('确认删除?')) return;
  try { await api(`/api/rules/${id}?app_id=${appId}`,{method:'DELETE'}); loadRules(); }
  catch(e){toast(e.message,true);}
}

// ---------------- 节点集群 ----------------
const ROLE_LABEL = { primary:['主节点','on'], default:['默认','udp'], backup:['备用','off'] };
function roleBadge(r) {
  const v = ROLE_LABEL[r] || ROLE_LABEL.primary;
  return `<span class="badge ${v[1]}">${v[0]}</span>`;
}
async function loadNodes() {
  try {
    const nodes = await api('/api/nodes') || [];
    document.querySelector('#tbl-nodes tbody').innerHTML = nodes.map(n => `
      <tr><td>${n.id}</td><td>${esc(n.name)}</td>
      <td><b>${esc(n.area||'-')}</b></td>
      <td>${roleBadge(n.node_role)}</td>
      <td class="mono">${esc(n.public_ip)}</td><td class="mono">${n.tcp_port} / ${n.udp_port}</td>
      <td>${esc(n.node_group)}</td>
      <td><span class="loadbar"><i style="width:${Math.min(n.load_pct,100)}%;background:${n.load_pct>80?'var(--danger)':'var(--ok)'}"></i></span>${n.load_pct}%</td>
      <td>${n.availability}%</td><td>${seenText(n)}</td>
      <td>${nodeStatusBadge(n)}</td>
      <td><button class="btn danger sm" onclick="deleteNode(${n.id})">删除</button></td></tr>`).join('')
      || '<tr><td colspan="12" style="color:var(--text-2)">暂无节点</td></tr>';
  } catch(e){toast(e.message,true);}
}
// 节点状态徽标:
//   心跳新鲜且 status=online  → 在线 (绿)
//   心跳新鲜但 status≠online  → 状态异常, 提示排查 (黄), 不再误报「离线」
//   心跳超时                   → 离线 (红)
function nodeStatusBadge(n) {
  if (n.alive && n.status === 'online') return '<span class="badge on">在线</span>';
  if (n.alive) {
    return `<span class="badge udp" title="心跳正常但状态为 ${esc(n.status)}, 调度不会下发该节点">状态异常 (${esc(n.status)})</span>`;
  }
  const tip = n.status === 'drain' ? '节点被置为排空中' : '心跳超时, 请检查节点进程与 console 连通性';
  return `<span class="badge off" title="${tip}">离线${n.status && n.status !== 'offline' ? ' (' + esc(n.status) + ')' : ''}</span>`;
}
// 「最近心跳」列: 优先显示服务器算好的相对秒数 seen_ago_sec。
// last_seen 是数据库服务器时间, 与运维机器时区不一致时会看起来差几小时,
// 容易误判成「节点很久没心跳」, 所以以相对时间为准, 绝对时间放 tooltip。
function seenText(n) {
  const s = n.seen_ago_sec;
  const abs = esc(n.last_seen || '-');
  if (s === undefined || s === null || s < 0) return `<span title="${abs}">${abs}</span>`;
  let rel;
  if (s < 60) rel = s + ' 秒前';
  else if (s < 3600) rel = Math.floor(s / 60) + ' 分钟前';
  else if (s < 86400) rel = Math.floor(s / 3600) + ' 小时前';
  else rel = Math.floor(s / 86400) + ' 天前';
  const color = s <= 30 ? 'var(--ok)' : (s <= 120 ? 'var(--warn)' : 'var(--text-2)');
  return `<span style="color:${color}" title="服务器时间: ${abs}">${rel}</span>`;
}
async function createNode() {
  const area = document.getElementById('node-area').value;
  const group = document.getElementById('node-group').value;
  const name = document.getElementById('node-name').value.trim();
  const ip = document.getElementById('node-ip').value.trim();
  if (!name || !ip) { toast('请填写节点名称与公网IP', true); return; }
  const payload = { name, area, node_role: document.getElementById('node-role').value,
    node_group: group, public_ip: ip,
    tcp_port: +document.getElementById('node-tcp').value || 9001,
    udp_port: +document.getElementById('node-udp').value || 9002,
    weight: 100, status: 'online' };
  try {
    await api('/api/nodes', { method:'POST', body: JSON.stringify(payload) });
    closeModal('modal-node'); toast('节点已添加, 等待心跳上报'); loadNodes(); loadLineGroups();
  } catch(e){ toast(e.message, true); }
}
// 选「默认」大区时, 节点只能作为兜底, 角色自动切到 default
function syncNodeRoleByArea() {
  const area = document.getElementById('node-area').value;
  const role = document.getElementById('node-role');
  if (area === '默认') { role.value = 'default'; role.disabled = true; }
  else { role.disabled = false; }
}
async function deleteNode(id) {
  if (!confirm('确认删除该节点?')) return;
  try { await api(`/api/nodes/${id}`,{method:'DELETE'}); loadNodes(); loadLineGroups(); }
  catch(e){toast(e.message,true);}
}

// ---------------- GA 线路 ----------------
async function fillNodeSelect() {
  try {
    const nodes = await api('/api/nodes') || [];
    const rn = { primary:'主', default:'默认', backup:'备用' };
    document.getElementById('ga-node').innerHTML = nodes.map(n =>
      `<option value="${n.id}">#${n.id} ${esc(n.name)} (${esc(n.public_ip)}) · ${esc(n.area||'-')} · ${rn[n.node_role]||'主'}</option>`).join('')
      || '<option value="">请先在节点集群新增节点</option>';
  } catch(e){ toast(e.message, true); }
}
async function loadGAEndpoints() {
  try {
    const list = await api('/api/ga/endpoints') || [];
    document.querySelector('#tbl-ga tbody').innerHTML = list.map(g => {
      const ports = (g.ports||[]).map(p =>
        `<span class="badge">${p.service_id?esc(p.service_id)+':':''}${p.listen_port}/${p.protocol}</span>`).join(' ') || '-';
      return `<tr><td>${g.id}</td><td>${esc(g.name)}</td><td class="mono">${esc(g.accelerator_id||'-')}</td>
      <td>${esc(g.area||'-')} / ${esc(g.region)}</td><td class="mono">${esc(g.public_ip)}</td>
      <td>${ports}</td>
      <td>#${g.backend_node_id}${g.backend_alive?'':' <span class="badge off">后端离线</span>'}</td>
      <td>${g.load_pct}%</td><td>${g.weight}</td>
      <td><span class="badge ${g.enabled&&g.backend_alive?'on':'off'}">${g.enabled?(g.backend_alive?'可用':'后端离线'):'停用'}</span></td>
      <td><button class="btn ghost sm" onclick="toggleGAEndpoint(${g.id},${g.enabled?0:1})">${g.enabled?'停用':'启用'}</button>
      <button class="btn danger sm" onclick="deleteGAEndpoint(${g.id})">删除</button></td></tr>`;
    }).join('') || '<tr><td colspan="11" style="color:var(--text-2)">暂无 GA 入口（主用线路需至少一个 GA 入口）</td></tr>';
  } catch(e){ toast(e.message, true); }
}
// ---------------- GA 端口映射（结构化行：业务ID + 端口 + 协议） ----------------
const PORT_PROTOS = ['tcp', 'udp'];

function portRowHTML(svc, port, proto) {
  return `<div class="port-row">
    <input class="port-svc" placeholder="业务ID（可选）" maxlength="64" value="${esc(svc||'')}">
    <input class="port-num" type="text" inputmode="numeric" autocomplete="off"
           placeholder="端口 1-65535" maxlength="5" value="${port||''}"
           oninput="this.value=this.value.replace(/[^0-9]/g,'').slice(0,5)">
    <select class="port-proto">
      <option value="tcp"${(proto||'tcp')==='tcp'?' selected':''}>TCP</option>
      <option value="udp"${proto==='udp'?' selected':''}>UDP</option>
    </select>
    <button type="button" class="btn ghost sm" onclick="this.closest('.port-row').remove()">删除</button>
  </div>`;
}
function addPortRow(svc, port, proto) {
  const box = document.getElementById('ga-port-rows');
  if (!box) return;
  box.insertAdjacentHTML('beforeend', portRowHTML(svc, port, proto));
}
function resetPortRows() { const box = document.getElementById('ga-port-rows'); if (box) box.innerHTML = portRowHTML('', '', 'tcp'); }
// 收集端口行: 端口必须是 1-65535 的数字, 协议只能是 tcp/udp, 同一协议端口不可重复
function collectGAPorts() {
  const rows = [...document.querySelectorAll('#ga-port-rows .port-row')];
  const out = [], seen = {};
  for (let i = 0; i < rows.length; i++) {
    const svc = rows[i].querySelector('.port-svc').value.trim();
    const raw = rows[i].querySelector('.port-num').value.trim();
    const proto = (rows[i].querySelector('.port-proto').value || 'tcp').toLowerCase();
    if (!raw) { toast(`第 ${i+1} 行还没填端口`, true); return null; }
    if (!/^\d+$/.test(raw)) { toast(`第 ${i+1} 行端口只能填数字`, true); return null; }
    const port = parseInt(raw, 10);
    if (!port || port < 1 || port > 65535) { toast(`第 ${i+1} 行端口超出范围（1-65535）`, true); return null; }
    if (PORT_PROTOS.indexOf(proto) < 0) { toast(`第 ${i+1} 行协议只能选 TCP 或 UDP`, true); return null; }
    const key = proto + ':' + port;
    if (seen[key]) { toast(`端口 ${port}/${proto.toUpperCase()} 重复`, true); return null; }
    seen[key] = 1;
    out.push({ service_id: svc, protocol: proto, listen_port: port, enabled: true });
  }
  return out;
}
async function createGAEndpoint() {
  const name = document.getElementById('ga-name').value.trim();
  const ip = document.getElementById('ga-ip').value.trim();
  const nodeId = +document.getElementById('ga-node').value;
  if (!name || !ip || !nodeId) { toast('请填写入口名称、加速 IP 并选择回源节点', true); return; }
  const ports = collectGAPorts();
  if (ports === null) return;
  if (!ports.length) { toast('请至少添加一个端口', true); return; }
  const payload = {
    name,
    accelerator_id: document.getElementById('ga-acc').value.trim(),
    region: document.getElementById('ga-region').value.trim(),
    area: document.getElementById('ga-area').value,
    public_ip: ip,
    backend_node_id: nodeId,
    ports: ports,
    node_group: '',
    weight: +document.getElementById('ga-weight').value || 100,
    enabled: true,
  };
  try {
    await api('/api/ga/endpoints', { method:'POST', body:JSON.stringify(payload) });
    closeModal('modal-ga'); toast('已加入调度, 10s 内客户端生效'); loadGAEndpoints();
  } catch(e){ toast(e.message, true); }
}
async function toggleGAEndpoint(id, enabled) {
  try {
    const list = await api('/api/ga/endpoints') || [];
    const g = list.find(x => x.id === id); if (!g) return;
    g.enabled = !!enabled;
    await api(`/api/ga/endpoints/${id}`, { method:'PUT', body:JSON.stringify(g) });
    loadGAEndpoints();
  } catch(e){ toast(e.message, true); }
}
async function deleteGAEndpoint(id) {
  if (!confirm('确认删除该 GA 入口?')) return;
  try { await api(`/api/ga/endpoints/${id}`, { method:'DELETE' }); loadGAEndpoints(); }
  catch(e){ toast(e.message, true); }
}

// ---------------- 策略 ----------------
// 国家/地区列表 (代码, 中文名) — 控制台多选使用
const COUNTRIES = [
  ['CN','中国'],['HK','中国香港'],['MO','中国澳门'],['TW','中国台湾'],
  ['US','美国'],['JP','日本'],['KR','韩国'],['SG','新加坡'],['MY','马来西亚'],
  ['TH','泰国'],['VN','越南'],['PH','菲律宾'],['ID','印度尼西亚'],['IN','印度'],
  ['PK','巴基斯坦'],['BD','孟加拉国'],['LK','斯里兰卡'],['NP','尼泊尔'],['MM','缅甸'],
  ['KH','柬埔寨'],['LA','老挝'],['BN','文莱'],['MN','蒙古'],
  ['AU','澳大利亚'],['NZ','新西兰'],
  ['GB','英国'],['DE','德国'],['FR','法国'],['IT','意大利'],['ES','西班牙'],
  ['PT','葡萄牙'],['NL','荷兰'],['BE','比利时'],['CH','瑞士'],['AT','奥地利'],
  ['SE','瑞典'],['NO','挪威'],['DK','丹麦'],['FI','芬兰'],['PL','波兰'],
  ['CZ','捷克'],['GR','希腊'],['IE','爱尔兰'],['HU','匈牙利'],['RO','罗马尼亚'],
  ['RU','俄罗斯'],['UA','乌克兰'],['TR','土耳其'],
  ['CA','加拿大'],['MX','墨西哥'],['BR','巴西'],['AR','阿根廷'],['CL','智利'],
  ['CO','哥伦比亚'],['PE','秘鲁'],
  ['AE','阿联酋'],['SA','沙特阿拉伯'],['IL','以色列'],['QA','卡塔尔'],['KW','科威特'],
  ['EG','埃及'],['ZA','南非'],['NG','尼日利亚'],['KE','肯尼亚'],['MA','摩洛哥'],
  ['IR','伊朗'],['IQ','伊拉克'],['KZ','哈萨克斯坦'],['UZ','乌兹别克斯坦'],
  ['ZZ','未知地区'],
];
function countryName(code) { const f = COUNTRIES.find(x => x[0] === code); return f ? f[1] : code; }
let SELECTED_COUNTRIES = new Set();
function renderCountryPicker(kw) {
  const k = (kw || '').trim().toLowerCase();
  const list = COUNTRIES.filter(([c, n]) => !k || n.includes(k) || c.toLowerCase().includes(k));
  document.getElementById('country-picker').innerHTML = list.map(([c, n]) =>
    `<div class="country-item ${SELECTED_COUNTRIES.has(c)?'on':''}" onclick="toggleCountry('${c}')">
       <span>${esc(n)}</span>
       <span style="margin-left:auto;color:var(--text-2);font-size:11px;font-family:Consolas,monospace">${c}</span>
     </div>`).join('') || '<div class="hint">没有匹配的国家/地区</div>';
}
function renderSelectedCountries() {
  const box = document.getElementById('country-selected');
  if (!SELECTED_COUNTRIES.size) {
    box.innerHTML = '<span style="color:var(--text-2);font-size:12px">尚未选择</span>';
    return;
  }
  box.innerHTML = [...SELECTED_COUNTRIES].map(c =>
    `<span class="country-chip">${esc(countryName(c))} <i onclick="toggleCountry('${c}')">✕</i></span>`).join('');
}
function toggleCountry(code) {
  if (SELECTED_COUNTRIES.has(code)) SELECTED_COUNTRIES.delete(code);
  else SELECTED_COUNTRIES.add(code);
  renderCountryPicker(document.getElementById('country-search').value);
  renderSelectedCountries();
}
function filterCountryList() { renderCountryPicker(document.getElementById('country-search').value); }
async function initCountryPicker() {
  SELECTED_COUNTRIES = new Set();
  document.getElementById('country-search').value = '';
  document.getElementById('country-note').value = '';
  document.getElementById('country-sid').value = '';
  document.getElementById('country-mode').value = 'deny';
  renderCountryPicker('');
  renderSelectedCountries();
  try {
    const apps = await api('/api/apps') || [];
    document.getElementById('country-app').innerHTML = '<option value="0">全局（所有 APP）</option>' +
      apps.map(a => `<option value="${a.id}">#${a.id} ${esc(a.name)}</option>`).join('');
  } catch(e) { /* 忽略 */ }
}
async function loadPolicies() { await Promise.all([loadCountry(), loadBlacklist(), loadCC()]); }
async function loadCountry() {
  try {
    const [list, apps] = await Promise.all([api('/api/policies/country'), api('/api/apps')]);
    const names = Object.fromEntries((apps||[]).map(a=>[a.id,a.name]));
    document.querySelector('#tbl-country tbody').innerHTML = (list||[]).map(p => `
      <tr><td>${p.id}</td><td>${p.app_id===0?'全局':esc(names[p.app_id]||('#'+p.app_id))}</td>
      <td class="mono">${esc(p.service_id||'全部')}</td>
      <td><span class="badge ${p.mode==='allow'?'on':'udp'}">${p.mode}</span></td>
      <td>${(p.countries||'').split(',').filter(Boolean).map(c=>esc(countryName(c.trim()))).join('、')||'-'}</td>
      <td><span class="badge ${p.enabled?'on':'off'}">${p.enabled?'启用':'停用'}</span></td>
      <td>${esc(p.note)}</td><td><button class="btn danger sm" onclick="delPolicy('country',${p.id})">删除</button></td></tr>`).join('')
      || '<tr><td colspan="8" style="color:var(--text-2)">暂无国家 ACL</td></tr>';
  } catch(e){toast(e.message,true);}
}
async function saveCountry() {
  if (!SELECTED_COUNTRIES.size) { toast('请至少选择一个国家 / 地区', true); return; }
  const payload = { app_id:+document.getElementById('country-app').value||0,
    service_id:document.getElementById('country-sid').value.trim(),
    mode:document.getElementById('country-mode').value,
    countries:[...SELECTED_COUNTRIES].join(','),
    note:document.getElementById('country-note').value.trim(), enabled:true };
  try { await api('/api/policies/country',{method:'POST',body:JSON.stringify(payload)}); closeModal('modal-country'); toast('已下发 (10s 内全节点生效)'); loadCountry(); }
  catch(e){toast(e.message,true);}
}
async function loadBlacklist() {
  try {
    const list = await api('/api/policies/blacklist') || [];
    document.querySelector('#tbl-blacklist tbody').innerHTML = list.map(b => `
      <tr><td class="mono">${esc(b.ip_cidr)}</td><td>${b.app_id===0?'全局':b.app_id}</td>
      <td>${esc(b.reason)}</td><td>${esc(b.detail)}</td><td>${b.source_node||'-'}</td>
      <td>${esc(b.banned_at)}</td><td><button class="btn danger sm" onclick="delPolicy('blacklist',${b.id})">解封</button></td></tr>`).join('')
      || '<tr><td colspan="7" style="color:var(--text-2)">暂无黑名单</td></tr>';
  } catch(e){toast(e.message,true);}
}
async function addBlacklist() {
  const payload = { ip_cidr:document.getElementById('bl-ip').value.trim(),
    app_id:+document.getElementById('bl-app').value||0,
    expire_mins:+document.getElementById('bl-mins').value||0,
    detail:document.getElementById('bl-detail').value.trim(), reason:'manual' };
  if (!payload.ip_cidr) { toast('请填写 IP 或 CIDR', true); return; }
  try { await api('/api/policies/blacklist',{method:'POST',body:JSON.stringify(payload)}); closeModal('modal-blacklist'); toast('已封禁'); loadBlacklist(); }
  catch(e){toast(e.message,true);}
}
async function loadCC() {
  try {
    const list = await api('/api/policies/cc') || [];
    const apps = await api('/api/apps') || [];
    const names = Object.fromEntries(apps.map(a=>[a.id,a.name]));
    document.querySelector('#tbl-cc tbody').innerHTML = list.map(p => `
      <tr><td>${p.id}</td><td>${p.app_id===0?'全局':esc(names[p.app_id]||('#'+p.app_id))}</td>
      <td class="mono">${esc(p.service_id||'全部')}</td><td>${p.window_sec}s</td><td>${p.max_requests}</td>
      <td><span class="badge ${p.action==='ban'?'reason':'udp'}">${p.action}</span></td><td>${p.ban_minutes}分钟</td>
      <td><span class="badge ${p.enabled?'on':'off'}">${p.enabled?'启用':'停用'}</span></td>
      <td><button class="btn danger sm" onclick="delPolicy('cc',${p.id})">删除</button></td></tr>`).join('')
      || '<tr><td colspan="9" style="color:var(--text-2)">暂无 CC 策略</td></tr>';
  } catch(e){toast(e.message,true);}
}
async function saveCC() {
  const payload = { app_id:+document.getElementById('cc-app').value||0,
    service_id:document.getElementById('cc-sid').value.trim(),
    window_sec:+document.getElementById('cc-window').value,
    max_requests:+document.getElementById('cc-max').value,
    action:document.getElementById('cc-action').value,
    ban_minutes:+document.getElementById('cc-ban').value,
    note:document.getElementById('cc-note').value.trim(), enabled:true };
  try { await api('/api/policies/cc',{method:'POST',body:JSON.stringify(payload)}); closeModal('modal-cc'); toast('CC 策略已下发'); loadCC(); }
  catch(e){toast(e.message,true);}
}
async function delPolicy(type, id) {
  if (!confirm('确认删除?')) return;
  const map = { country:'country', blacklist:'blacklist', cc:'cc' };
  try { await api(`/api/policies/${map[type]}/${id}`,{method:'DELETE'}); loadPolicies(); }
  catch(e){toast(e.message,true);}
}

// ---------------- 链路日志 ----------------
async function loadAppFilter() {
  try {
    const apps = await api('/api/apps') || [];
    const sel = document.getElementById('log-app');
    if (sel) sel.innerHTML = '<option value="">全部 APP</option>' + apps.map(a=>`<option value="${a.id}">${esc(a.name)}</option>`).join('');
    const cSel = document.getElementById('log-country');
    if (cSel && cSel.options.length <= 1) {
      ['CN','HK','SG','US','JP','KR','TW','ZZ'].forEach(c => cSel.add(new Option(c,c)));
    }
  } catch(e){}
}
function clearLogFilters() {
  ['log-trace','log-ip','log-service','log-start','log-end'].forEach(id=>document.getElementById(id).value='');
  ['log-country','log-status','log-app'].forEach(id=>document.getElementById(id).value='');
  loadLogs();
}
async function loadLogs() {
  const p = new URLSearchParams();
  const map = { 'log-trace':'trace_id','log-ip':'ip','log-service':'service_id',
    'log-country':'country','log-status':'status','log-app':'app_id' };
  Object.entries(map).forEach(([id,key])=>{ const v=document.getElementById(id).value.trim(); if(v) p.set(key,v); });
  const start = document.getElementById('log-start').value, end = document.getElementById('log-end').value;
  if (start) p.set('start', start.replace('T',' ')+':00');
  if (end) p.set('end', end.replace('T',' ')+':00');
  p.set('limit','200');
  try {
    const logs = await api('/api/logs/requests?'+p.toString()) || [];
    const apps = await api('/api/apps') || [];
    const names = Object.fromEntries(apps.map(a=>[a.id,a.name]));
    document.querySelector('#tbl-logs tbody').innerHTML = logs.map(l => `
      <tr><td class="mono" title="${esc(l.trace_id)}">${esc(l.trace_id.slice(0,8))}…</td>
      <td>${esc(l.connected_at)}</td><td>${esc(names[l.app_id]||(l.app_id||'-'))}</td>
      <td class="mono">${esc(l.service_id||'-')}</td><td><span class="badge ${l.protocol}">${l.protocol.toUpperCase()}</span></td>
      <td class="mono">${esc(l.client_ip)}</td><td>${esc(l.country)}</td>
      <td>${esc(l.auth_result)}</td><td>${esc(l.country_result)}</td><td>${esc(l.cc_result)}</td>
      <td class="mono">${l.upstream_ip?esc(l.upstream_ip)+':'+l.upstream_port+' '+esc(l.upstream_mode)+'<br><small>'+l.upstream_connect_ms+'ms</small>':'-'}</td>
      <td><span class="badge ${l.status==='success'?'on':'reason'}">${esc(l.status)}</span></td>
      <td>${l.duration_ms}ms</td>
      <td><button class="btn ghost sm" onclick='showLog(${JSON.stringify(l).replace(/'/g,"\\'")})'>详情</button></td></tr>`).join('')
      || '<tr><td colspan="14" style="color:var(--text-2)">暂无匹配日志 (节点处理后自动上报)</td></tr>';
    document.getElementById('log-count').textContent = `共 ${logs.length} 条 (最多200条)`;
  } catch(e){toast(e.message,true);}
}
function showLog(log) {
  document.getElementById('log-detail-title').textContent = '链路详情 · '+log.trace_id;
  document.getElementById('log-detail').textContent = JSON.stringify(log, null, 2);
  document.getElementById('modal-log').classList.remove('hidden');
}

// ---------------- 接口调用日志 ----------------
function clearAPILogFilters() {
  ['api-path','api-ip','api-start','api-end'].forEach(id=>document.getElementById(id).value='');
  ['api-method','api-status','api-source'].forEach(id=>document.getElementById(id).value='');
  loadAPILogs();
}
async function loadAPILogs() {
  const p = new URLSearchParams();
  const map = { 'api-path':'path','api-method':'method','api-status':'status','api-ip':'client_ip','api-source':'source' };
  Object.entries(map).forEach(([id,key])=>{ const v=document.getElementById(id).value.trim(); if(v) p.set(key,v); });
  const start = document.getElementById('api-start').value, end = document.getElementById('api-end').value;
  if (start) p.set('start', start.replace('T',' ')+':00');
  if (end) p.set('end', end.replace('T',' ')+':00');
  p.set('limit','200');
  try {
    const [logs, stats] = await Promise.all([
      api('/api/logs/api?'+p.toString()), api('/api/logs/api/stats?minutes=10')]);
    document.querySelector('#tbl-api-logs tbody').innerHTML = (logs||[]).map(l => {
      const st = l.status>=500 ? 'reason' : (l.status>=400 ? 'udp' : 'on');
      return `<tr><td class="mono" title="${esc(l.trace_id)}">${esc(l.trace_id)}</td>
      <td>${esc(l.called_at)}</td><td><span class="badge ${l.method==='GET'?'on':'udp'}">${esc(l.method)}</span></td>
      <td class="mono">${esc(l.path)}</td><td><span class="badge ${st}">${l.status}</span></td>
      <td>${l.duration_ms}ms</td><td>${esc(l.source)}</td><td class="mono">${esc(l.client_ip)}</td>
      <td>${esc(l.error||'-')}</td>
      <td><button class="btn ghost sm" onclick='showAPILog(${JSON.stringify(l).replace(/'/g,"\\'")})'>详情</button></td></tr>`;
    }).join('') || '<tr><td colspan="10" style="color:var(--text-2)">暂无接口调用记录 (发起任意请求后 2 秒内可见)</td></tr>';
    document.getElementById('api-log-count').textContent = `共 ${logs.length} 条 (最多200条)`;
    if (stats) {
      document.getElementById('api-st-total').textContent = stats.total||0;
      document.getElementById('api-st-errors').textContent = stats.errors||0;
      document.getElementById('api-st-avg').textContent = Math.round(stats.avg_ms||0);
      document.getElementById('api-st-admin').textContent = stats.admin||0;
      document.getElementById('api-st-schedule').textContent = stats.schedule||0;
      document.getElementById('api-st-node').textContent = stats.node||0;
    }
  } catch(e){ toast(e.message, true); }
}
function showAPILog(log) {
  document.getElementById('api-log-detail-title').textContent = '接口调用详情 · '+log.trace_id;
  document.getElementById('api-log-detail').textContent = JSON.stringify(log, null, 2);
  document.getElementById('modal-api-log').classList.remove('hidden');
}

// ---------------- 安全事件 ----------------
// 网关上报的 event_type 取值 (见 internal/gateway/*)
const EVENT_LABEL = {
  country: '国家/地区拦截',
  cc: 'CC 攻击限流',
  scan: '端口/协议扫描',
  bad_signature: '签名校验失败',
  replay: '重放攻击',
  flood: 'UDP 洪泛',
};
let SEC_BUSY = false;
async function loadSecurity() {
  if (SEC_BUSY) return;
  SEC_BUSY = true;
  try {
    const type = document.getElementById('sec-filter-type') ? document.getElementById('sec-filter-type').value : '';
    const qs = new URLSearchParams({ limit: '100' });
    if (type) qs.set('type', type);
    const [events, st] = await Promise.all([
      api('/api/monitor/events?' + qs.toString()),
      api('/api/monitor/events/stats?minutes=60').catch(() => null)]);
    const list = events || [];
    document.querySelector('#tbl-events tbody').innerHTML = list.map(e => `
      <tr><td>${esc(e.created_at)}</td><td>${e.app_id||'-'}</td><td>${e.node_id||'-'}</td>
      <td class="mono">${esc(e.src_ip)}</td>
      <td><span class="badge reason">${esc(EVENT_LABEL[e.event_type]||e.event_type)}</span></td>
      <td>${esc(e.detail)}</td>
      <td><button class="btn ghost sm" onclick="addBlacklistQuick('${esc(e.src_ip)}')">拉黑</button></td></tr>`).join('')
      || '<tr><td colspan="7" style="color:var(--text-2)">暂无安全事件</td></tr>';
    document.getElementById('sec-count').textContent = '最近 ' + list.length + ' 条';
    if (st) {
      document.getElementById('sec-st-total').textContent = st.total || 0;
      document.getElementById('sec-st-hour').textContent = st.last_hour || 0;
      document.getElementById('sec-st-today').textContent = st.today || 0;
      document.getElementById('sec-st-ips').textContent = st.unique_ips || 0;
    }
  } catch(e){toast(e.message,true);}
  finally { SEC_BUSY = false; }
}
// 从安全页一键把来源 IP 拉进黑名单
async function addBlacklistQuick(ip) {
  if (!ip || ip === 'undefined') { toast('该事件没有来源 IP', true); return; }
  if (!confirm(`确认将 ${ip} 加入黑名单？该 IP 之后的连接会被直接拒绝。`)) return;
  try {
    await api('/api/policies/blacklist', { method: 'POST', body: JSON.stringify({
      ip_cidr: ip, reason: 'manual', detail: '控制台一键拉黑（安全事件）' }) });
    toast(ip + ' 已加入黑名单'); loadSecurity();
  } catch(e) { toast(e.message, true); }
}

// ---------------- 租户监控 (纯 SVG 图表, 无外部依赖) ----------------
let MONITOR_APPS = [];
const CHART_COLORS = ['#2563eb','#16a34a','#d97706','#dc2626','#7c3aed','#0891b2','#db2777','#4d7c0f'];
function svgLine(container, points, color) {
  const el = document.getElementById(container); if(!el) return;
  if (!points || !points.length) { el.innerHTML='<div class="chart-empty">暂无数据</div>'; return; }
  const w=520,h=180,pad=28;
  const vals=points.map(p=>p.v); const max=Math.max(1,...vals);
  const step=(w-pad*2)/Math.max(1,points.length-1);
  const xy=points.map((p,i)=>[pad+i*step, h-pad-(p.v/max)*(h-pad*2)]);
  const poly=xy.map(p=>p.join(',')).join(' ');
  const area=`${pad},${h-pad} ${poly} ${xy[xy.length-1][0]},${h-pad}`;
  el.innerHTML=`<svg viewBox="0 0 ${w} ${h}" width="100%" height="180">
    <line x1="${pad}" y1="${h-pad}" x2="${w-pad}" y2="${h-pad}" stroke="#e4e9f0"/>
    <polygon points="${area}" fill="${color}" opacity="0.10"/>
    <polyline points="${poly}" fill="none" stroke="${color}" stroke-width="2"/>
    ${xy.map((p,i)=>i%Math.ceil(xy.length/6)===0?`<circle cx="${p[0]}" cy="${p[1]}" r="2.5" fill="${color}"/>`:'').join('')}
    <text x="${pad}" y="14" fill="#6b7280" font-size="11">峰值 ${fmtNum(max)}</text>
    <text x="${w-pad}" y="${h-8}" fill="#6b7280" font-size="11" text-anchor="end">${esc(points[points.length-1].k)}</text>
  </svg>`;
}
function svgBars(container, rows, color) {
  const el=document.getElementById(container); if(!el) return;
  if(!rows||!rows.length){el.innerHTML='<div class="chart-empty">暂无数据</div>';return;}
  const w=520,h=190,pad=28,rowH=Math.min(26,(h-pad)/rows.length);
  const max=Math.max(1,...rows.map(r=>r.v));
  el.innerHTML=`<svg viewBox="0 0 ${w} ${h}" width="100%" height="190">${rows.map((r,i)=>{
    const y=pad+i*rowH, bw=(w-pad-120)*(r.v/max);
    return `<text x="4" y="${y+rowH*0.65}" font-size="11" fill="#374151">${esc(r.k)}</text>
      <rect x="116" y="${y+3}" width="${bw}" height="${rowH-7}" rx="3" fill="${color||CHART_COLORS[i%CHART_COLORS.length]}" opacity="0.85"/>
      <text x="${w-8}" y="${y+rowH*0.65}" font-size="11" fill="#6b7280" text-anchor="end">${fmtNum(r.v)}</text>`;
  }).join('')}</svg>`;
}
function fmtNum(n){ n=+n||0; if(n>=1e9)return (n/1e9).toFixed(1)+'G'; if(n>=1e6)return (n/1e6).toFixed(1)+'M';
  if(n>=1e3)return (n/1e3).toFixed(1)+'K'; return String(n); }
async function loadMonitorView(){
  try{
    MONITOR_APPS = await api('/api/apps') || [];
    const sel=document.getElementById('monitor-app');
    sel.innerHTML=MONITOR_APPS.map(a=>`<option value="${a.id}">${esc(a.name)}</option>`).join('')
      || '<option value="">暂无 APP</option>';
    if(MONITOR_APPS.length) loadMonitor();
  }catch(e){toast(e.message,true);}
}
async function loadMonitor(){
  const appId=+document.getElementById('monitor-app').value; if(!appId) return;
  const minutes=+document.getElementById('monitor-window').value||10;
  try{
    const m=await api(`/api/monitor/app?app_id=${appId}&minutes=${minutes}`); if(!m) return;
    const r=m.realtime||{};
    document.getElementById('mon-bps').textContent=fmtNum(r.bandwidth_bps);
    document.getElementById('mon-peak').textContent=fmtNum(r.peak_bps);
    document.getElementById('mon-conns').textContent=fmtNum(r.connections);
    document.getElementById('mon-terms').textContent=fmtNum(r.active_terminals);
    document.getElementById('mon-p95').textContent=fmtNum(r.p95_ms);
    document.getElementById('mon-p99').textContent=fmtNum(r.p99_ms);
    document.getElementById('mon-ttfb').textContent=fmtNum(r.ttfb_avg_ms);
    document.getElementById('mon-errrate').textContent=(r.error_rate||0).toFixed(2);
    svgLine('chart-bandwidth',(m.series||[]).map(p=>({k:p.time,v:p.bps})),'#2563eb');
    svgLine('chart-conns',(m.series||[]).map(p=>({k:p.time,v:p.connections})),'#0891b2');
    svgLine('chart-error',(m.error_rate_series||[]).map(p=>({k:p.time,v:p.error_rate})),'#dc2626');
    svgBars('chart-terminals',(m.terminal_types||[]).map(x=>({k:x.name,v:x.value})));
    svgBars('chart-status',(m.status_dist||[]).map(x=>({k:x.name,v:x.value})));
    svgBars('chart-latency',(m.latency_buckets||[]).map(x=>({k:x.name,v:x.value})),'#7c3aed');
    svgBars('chart-upstream',(m.upstream_status||[]).map(x=>({k:x.name,v:x.value})),'#16a34a');
    svgBars('chart-slowurls',(m.slow_urls||[]).map(x=>({k:x.service_id||'-',v:x.p95_ms})),'#d97706');
  }catch(e){toast(e.message,true);}
}

function openPasswordModal() {
  document.getElementById('pwd-user').value = CURRENT_USER || '-';
  document.getElementById('pwd-old').value = '';
  document.getElementById('pwd-new').value = '';
  document.getElementById('pwd-new2').value = '';
  openModal('modal-password');
  setTimeout(() => document.getElementById('pwd-old').focus(), 50);
}
async function submitPassword() {
  const oldPwd = document.getElementById('pwd-old').value;
  const newPwd = document.getElementById('pwd-new').value;
  const newPwd2 = document.getElementById('pwd-new2').value;
  if (!oldPwd) { toast('请输入原密码', true); return; }
  if (newPwd !== newPwd2) { toast('两次输入的新密码不一致', true); return; }
  if (newPwd.length < 8) { toast('新密码至少 8 位', true); return; }
  if (!/[a-zA-Z]/.test(newPwd) || !/[0-9]/.test(newPwd)) {
    toast('新密码需同时包含字母和数字', true); return;
  }
  const btn = document.getElementById('pwd-submit'); btn.disabled = true;
  try {
    await api('/api/auth/password', { method: 'POST',
      body: JSON.stringify({ old_password: oldPwd, new_password: newPwd }) });
    closeModal('modal-password');
    toast('密码已修改，其他设备已强制下线');
  } catch (e) { toast(e.message, true); }
  finally { btn.disabled = false; }
}

if (TOKEN) api('/api/apps').then(enterMain).catch(()=>doLogout());
else document.getElementById('login-view').classList.remove('hidden');

// 定时刷新: 只刷当前可见视图, 且与手动刷新共用防重入标记,
// 不会因为切页 / 点了刷新按钮而叠加请求。
const isVisible = id => { const el = document.getElementById(id); return el && !el.classList.contains('hidden'); };
setInterval(() => {
  if (!TOKEN) return;
  if (document.hidden) return;            // 页面在后台时不刷, 省资源也避免堆积
  if (isVisible('view-dashboard')) loadDashboard();
  else if (isVisible('view-monitor')) loadMonitor();
  else if (isVisible('view-security')) loadSecurity();
}, 10000);
// 从后台切回前台时补一次, 避免看到 10s 前的旧数据
document.addEventListener('visibilitychange', () => {
  if (!TOKEN || document.hidden) return;
  if (CURRENT_VIEW === 'dashboard') loadDashboard();
  else if (CURRENT_VIEW === 'monitor') loadMonitor();
  else if (CURRENT_VIEW === 'security') loadSecurity();
});
// 登录框回车直接登录
document.getElementById('login-pass')?.addEventListener('keydown', e => {
  if (e.key === 'Enter') doLogin();
});

// ---------------- 异常通知 ----------------
let ALERT_TYPES = [];
async function loadAlerts() { await Promise.all([loadAlertSettings(), loadAlertLogs()]); }
async function loadAlertSettings() {
  try {
    const s = await api('/api/alerts/settings');
    ALERT_TYPES = s.types_def || [];
    document.getElementById('alert-enabled').value = s.enabled ? '1' : '0';
    const tok = document.getElementById('alert-token');
    tok.value = '';
    tok.placeholder = s.has_token
      ? ('已配置 ' + s.bot_token_mask + '（留空表示不修改）')
      : '123456:ABC-DEF...';
    document.getElementById('alert-chat').value = s.chat_id || '';
    document.getElementById('alert-min-level').value = s.min_level || 'info';
    const raw = (s.types || '').trim();
    const picked = new Set(raw ? raw.split(',').map(x => x.trim()).filter(Boolean) : []);
    const all = raw === '';
    document.getElementById('alert-types').innerHTML = ALERT_TYPES.map(t => `
      <div class="alert-type-item ${(all || picked.has(t.key)) ? 'on' : ''}" data-key="${t.key}" onclick="toggleAlertType(this)">
        <span>${esc(t.name)}</span>
        <span style="margin-left:auto;font-size:11px;color:var(--text-2)">${t.key}</span>
      </div>`).join('');
    document.getElementById('alert-log-type').innerHTML = '<option value="">全部类型</option>' +
      ALERT_TYPES.map(t => `<option value="${t.key}">${esc(t.name)}</option>`).join('');
  } catch(e) { toast(e.message, true); }
}
function toggleAlertType(el) { el.classList.toggle('on'); }
async function saveAlertSettings() {
  const picked = [...document.querySelectorAll('#alert-types .alert-type-item.on')].map(e => e.dataset.key);
  const payload = {
    enabled: document.getElementById('alert-enabled').value === '1',
    bot_token: document.getElementById('alert-token').value.trim(),
    chat_id: document.getElementById('alert-chat').value.trim(),
    min_level: document.getElementById('alert-min-level').value,
    // 全选时存空串, 语义为「通知所有异常」, 后续新增类型自动纳入
    types: (ALERT_TYPES.length && picked.length === ALERT_TYPES.length) ? '' : picked.join(','),
  };
  try {
    await api('/api/alerts/settings', { method:'PUT', body: JSON.stringify(payload) });
    toast('配置已保存'); loadAlertSettings();
  } catch(e) { toast(e.message, true); }
}
async function testAlert() {
  try {
    await api('/api/alerts/test', { method:'POST' });
    toast('测试消息已发送，请查看 Telegram'); loadAlertLogs();
  } catch(e) { toast(e.message, true); }
}
async function loadAlertLogs() {
  try {
    const qs = new URLSearchParams();
    const t = document.getElementById('alert-log-type').value; if (t) qs.set('type', t);
    const l = document.getElementById('alert-log-level').value; if (l) qs.set('level', l);
    const logs = await api('/api/alerts/logs?' + qs.toString()) || [];
    const lv = { critical:['严重','critical'], warning:['警告','warning'], info:['提示','info'] };
    const st = { sent:['已发送','on'], failed:['发送失败','off'], skipped:['未推送','muted'], pending:['发送中','udp'] };
    document.querySelector('#tbl-alerts tbody').innerHTML = logs.map(x => {
      const a = lv[x.level] || lv.info, b = st[x.tg_status] || st.pending;
      return `<tr><td class="mono">${esc(x.ts)}</td>
        <td><span class="badge ${a[1]}">${a[0]}</span></td>
        <td>${esc(x.type)}</td><td>${esc(x.title)}</td>
        <td style="white-space:normal;max-width:460px">${esc(x.detail)}</td>
        <td><span class="badge ${b[1]}" title="${esc(x.tg_error || '')}">${b[0]}</span></td></tr>`;
    }).join('') || '<tr><td colspan="6" style="color:var(--text-2)">暂无异常记录</td></tr>';
  } catch(e) { toast(e.message, true); }
}
