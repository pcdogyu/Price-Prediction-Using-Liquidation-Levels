'use strict';
(() => {
  const base = document.querySelector('meta[name="app-base"]')?.content || '/';
  const refresh = document.getElementById('service-refresh');
  const tasks = document.getElementById('service-tasks');
  const logs = document.getElementById('service-logs');
  const errorBox = document.getElementById('service-error');
  const labels = { success: '成功', partial: '部分成功', failed: '失败', unknown: '暂无记录', disabled: '未启用' };

  function formatTime(value) {
    if (!value) return '暂无记录';
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return String(value);
    return new Intl.DateTimeFormat('zh-CN', {
      timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit',
      hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false
    }).format(date);
  }

  function cell(row, value, className) {
    const td = document.createElement('td');
    if (className) td.className = className;
    td.textContent = value == null || value === '' ? '—' : String(value);
    row.appendChild(td);
    return td;
  }

  function renderTasks(items) {
    tasks.replaceChildren();
    if (!items.length) {
      cell(tasks.insertRow(), '暂无定时任务配置');
      return;
    }
    items.forEach(task => {
      const row = tasks.insertRow();
      cell(row, task.name);
      const schedule = task.next_run_at ? task.schedule + ' · 下次 ' + formatTime(task.next_run_at) : task.schedule;
      cell(row, schedule);
      cell(row, formatTime(task.last_run_at), 'service-time');
      const result = document.createElement('td');
      const badge = document.createElement('span');
      badge.className = 'service-state service-state-' + (task.status || 'unknown');
      badge.textContent = labels[task.status] || task.status || '暂无记录';
      result.appendChild(badge);
      row.appendChild(result);
      const summary = document.createElement('td');
      summary.className = 'service-log-summary';
      if (task.latest_log) {
        const message = document.createElement('div');
        message.className = 'service-log-message';
        message.textContent = task.latest_log.message;
        summary.appendChild(message);
        if (task.latest_log.fields && Object.keys(task.latest_log.fields).length) {
          const fields = document.createElement('pre');
          fields.className = 'service-log-fields';
          fields.textContent = JSON.stringify(task.latest_log.fields);
          summary.appendChild(fields);
        }
      } else {
        summary.textContent = '暂无匹配的执行日志';
      }
      row.appendChild(summary);
    });
  }

  function renderLogs(items) {
    logs.replaceChildren();
    if (!items.length) {
      const row = logs.insertRow();
      cell(row, '暂无应用日志');
      return;
    }
    items.forEach(entry => {
      const row = logs.insertRow();
      cell(row, formatTime(entry.time), 'service-time');
      const level = cell(row, entry.level, 'service-state service-state-' + String(entry.level || '').toLowerCase());
      level.textContent = entry.level || '—';
      cell(row, entry.message);
      const fields = cell(row, '');
      if (entry.fields && Object.keys(entry.fields).length) {
        const pre = document.createElement('pre');
        pre.className = 'service-log-fields';
        pre.textContent = JSON.stringify(entry.fields, null, 2);
        fields.appendChild(pre);
      }
    });
  }

  async function load() {
    if (refresh.disabled) return;
    refresh.disabled = true;
    refresh.classList.add('is-saving');
    refresh.setAttribute('aria-busy', 'true');
    errorBox.hidden = true;
    try {
      const response = await fetch(base + 'api/v1/service-status', { cache: 'no-store', credentials: 'same-origin' });
      if (response.status === 401) { window.location.assign(base); return; }
      const data = await response.json();
      if (!response.ok) throw new Error(data.detail || ('HTTP ' + response.status));
      document.getElementById('service-alive').textContent = data.alive ? '运行中' : '已停止';
      document.getElementById('service-ready').textContent = data.ready ? '就绪' : '未就绪';
      document.getElementById('service-sources').textContent = (data.connected_sources || 0) + ' / ' + (data.total_sources || 0);
      document.getElementById('service-updated').textContent = '状态读取于 ' + formatTime(data.generated_at);
      renderTasks(Array.isArray(data.tasks) ? data.tasks : []);
      renderLogs(Array.isArray(data.latest_logs) ? data.latest_logs : []);
    } catch (err) {
      errorBox.textContent = '服务状态读取失败：' + (err && err.message ? err.message : String(err));
      errorBox.hidden = false;
    } finally {
      refresh.disabled = false;
      refresh.classList.remove('is-saving');
      refresh.removeAttribute('aria-busy');
    }
  }

  refresh.addEventListener('click', load);
  load();
  window.setInterval(() => { if (!document.hidden) load(); }, 60000);
})();
