/* ==================== Enterprise Admin — 公共 JS ==================== */

// API 请求封装
async function api(url, options = {}) {
    const opts = {
        headers: { 'Content-Type': 'application/json' },
        credentials: 'same-origin',
        ...options,
    };
    if (opts.body && typeof opts.body === 'object') {
        opts.body = JSON.stringify(opts.body);
    }
    try {
        const resp = await fetch(url, opts);
        if (resp.status === 401) { window.location.href = '/login'; return; }
        const data = await resp.json();
        // MFA 重定向
        if (data.require_mfa && !window.location.pathname.includes('/mfa')) {
            window.location.href = '/mfa';
            return;
        }
        return data;
    } catch (e) {
        return { code: -1, msg: '网络错误' };
    }
}

// 时间格式化
function fmtTime(t) {
    if (!t || t === '0001-01-01T00:00:00Z') return '-';
    const d = new Date(t);
    if (isNaN(d)) return '-';
    const p = n => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${p(d.getMonth()+1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

// Toast 提示
function showToast(msg, type = 'info') {
    const colors = {
        info: 'bg-cyan-500/20 border-cyan-500/40 text-cyan-300',
        success: 'bg-green-500/20 border-green-500/40 text-green-300',
        error: 'bg-red-500/20 border-red-500/40 text-red-300',
    };
    const t = document.createElement('div');
    t.className = `fixed top-6 right-6 z-[9999] px-5 py-3 rounded-lg border backdrop-blur-md shadow-lg ${colors[type]}`;
    t.style.animation = 'slideIn .3s ease-out';
    t.textContent = msg;
    document.body.appendChild(t);
    setTimeout(() => { t.style.animation = 'fadeOut .3s'; setTimeout(() => t.remove(), 300); }, 2500);
}

/* ==================== 确认弹窗（替代原生 confirm） ==================== */

let __confirmEl = null;
let __confirmResolve = null;

function __escHtml(s) {
    return String(s === null || s === undefined ? '' : s)
        .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
}

/**
 * confirmDialog 科技感确认弹窗（返回 Promise<boolean>）
 * 用法：if (!(await confirmDialog('确定删除？'))) return;
 *   opts: { title, okText, cancelText, danger }
 */
function confirmDialog(msg, opts) {
    opts = opts || {};
    const title = opts.title || '操作确认';
    const okText = opts.okText || '确认';
    const cancelText = opts.cancelText || '取消';
    const danger = opts.danger !== false;

    // 已有一个在展示：先按「取消」关掉，避免弹窗叠加
    if (__confirmResolve) {
        __confirmResolve(false);
    }

    return new Promise(resolve => {
        __confirmResolve = resolve;

        const overlay = document.createElement('div');
        overlay.className = 'confirm-overlay';
        overlay.innerHTML =
            '<div class="confirm-card" role="dialog" aria-modal="true">' +
            '  <div class="confirm-icon' + (danger ? ' danger' : '') + '">' +
            '    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">' +
            '      <path stroke-linecap="round" stroke-linejoin="round" d="M12 9v4m0 4h.01M10.29 3.86L1.82 18a2 2 0 001.71 3h16.94a2 2 0 001.71-3L13.71 3.86a2 2 0 00-3.42 0z"/>' +
            '    </svg>' +
            '  </div>' +
            '  <div class="confirm-title">' + __escHtml(title) + '</div>' +
            '  <div class="confirm-msg">' + __escHtml(msg) + '</div>' +
            '  <div class="confirm-actions">' +
            '    <button type="button" class="confirm-btn cancel">' + __escHtml(cancelText) + '</button>' +
            '    <button type="button" class="confirm-btn ok' + (danger ? ' danger' : '') + '">' + __escHtml(okText) + '</button>' +
            '  </div>' +
            '</div>';
        document.body.appendChild(overlay);
        __confirmEl = overlay;

        const okBtn = overlay.querySelector('.confirm-btn.ok');
        const cancelBtn = overlay.querySelector('.confirm-btn.cancel');

        let done = false;
        function cleanup(val) {
            if (done) return;
            done = true;
            document.removeEventListener('keydown', onKey);
            overlay.classList.remove('show');
            overlay.classList.add('closing');
            setTimeout(() => { if (overlay.parentNode) overlay.parentNode.removeChild(overlay); }, 150);
            if (__confirmEl === overlay) { __confirmEl = null; __confirmResolve = null; }
            resolve(val);
        }
        function onKey(e) {
            if (e.key === 'Escape') { e.preventDefault(); cleanup(false); }
            else if (e.key === 'Enter') { e.preventDefault(); cleanup(true); }
        }

        okBtn.addEventListener('click', () => cleanup(true));
        cancelBtn.addEventListener('click', () => cleanup(false));
        overlay.addEventListener('mousedown', e => { if (e.target === overlay) cleanup(false); });
        document.addEventListener('keydown', onKey);

        requestAnimationFrame(() => overlay.classList.add('show'));
        setTimeout(() => cancelBtn.focus(), 30);
    });
}

/* ==================== 分页 + 每页条数 + 表头排序 ==================== */

// 所有列表页共用的每页条数选项（后端上限 db.MaxPageSize = 200）
const PAGE_SIZE_OPTIONS = [10, 20, 50, 100, 200];

// 每页条数下拉框；sizeCallback 为字符串函数名，如 'changePageSize'
function pageSizeSelect(pageSize, sizeCallback) {
    let h = '<label class="pager-size">每页 <select class="tech-input text-sm" onchange="' + sizeCallback + '(this.value)">';
    PAGE_SIZE_OPTIONS.forEach(n => {
        h += `<option value="${n}"${Number(pageSize) === n ? ' selected' : ''}>${n} 条</option>`;
    });
    h += '</select></label>';
    return h;
}

// 分页渲染（始终渲染，即使只有 1 页，也要让「每页条数」可选）
//   sizeCallback 可选；传入后渲染每页条数下拉框
function renderPagination(container, total, page, pageSize, callback, sizeCallback) {
    const size = Math.max(1, Number(pageSize) || 10);
    const tp = Math.max(1, Math.ceil(total / size));
    const btn = (label, p, active) =>
        `<button onclick="${callback}(${p})" class="pager-btn${active ? ' active' : ''}">${label}</button>`;

    let h = '<div class="pager-bar">';
    h += `<span class="pager-total">共 <b>${total}</b> 条 · 第 ${page} / ${tp} 页</span>`;
    if (sizeCallback) h += pageSizeSelect(size, sizeCallback);
    h += '<div class="pager-btns">';
    if (page > 1) h += btn('上一页', page - 1, false);
    const s = Math.max(1, page - 2), e = Math.min(tp, page + 2);
    for (let i = s; i <= e; i++) h += btn(String(i), i, i === page);
    if (page < tp) h += btn('下一页', page + 1, false);
    h += '</div></div>';
    container.innerHTML = h;
}

// makeSorter 创建一个表头排序控制器（每个列表页一个）
//   - 表头写法：<th data-sort="列名" onclick="sorter.toggle('列名')">标题 <span class="sort-ind">↕</span></th>
//   - sorter.query() 返回 "sort_by=xx&sort_dir=asc"，直接拼到列表 API URL 上
//   - 后端按 db.SortColumns 白名单校验，非法列名回退默认排序
function makeSorter(defaultBy, defaultDir, onChange) {
    const s = {
        by: defaultBy || 'id',
        dir: defaultDir || 'desc',
        onChange: onChange,
        toggle(key) {
            if (this.by === key) { this.dir = this.dir === 'asc' ? 'desc' : 'asc'; }
            else { this.by = key; this.dir = 'asc'; }
            this.paint();
            this.onChange(1);
        },
        query() {
            return 'sort_by=' + encodeURIComponent(this.by) + '&sort_dir=' + encodeURIComponent(this.dir);
        },
        paint() {
            document.querySelectorAll('th[data-sort]').forEach(th => {
                const key = th.getAttribute('data-sort');
                const ind = th.querySelector('.sort-ind');
                const on = key === this.by;
                th.classList.toggle('sorted', on);
                if (ind) {
                    ind.textContent = on ? (this.dir === 'asc' ? '▲' : '▼') : '↕';
                    ind.className = 'sort-ind' + (on ? ' active' : '');
                }
            });
        }
    };
    s.paint();
    return s;
}

// 退出登录
async function logout() {
    await api('/api/logout', { method: 'POST' });
    window.location.href = '/login';
}

// 全选/反选
function toggleAll(checkboxClass, selectAllId) {
    const selectAll = document.getElementById(selectAllId);
    const items = document.querySelectorAll('.' + checkboxClass);
    items.forEach(item => { item.checked = selectAll.checked; });
}

// 获取选中的 ID 列表
function getSelectedIds(checkboxClass) {
    const ids = [];
    document.querySelectorAll('.' + checkboxClass + ':checked').forEach(cb => {
        ids.push(parseInt(cb.value));
    });
    return ids;
}
