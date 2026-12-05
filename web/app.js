'use strict';

const node = (id) => document.getElementById(id);
const prefix = document.querySelector('meta[name="app-prefix"]').content;
const legacyEntry = prefix.endsWith('/index.cgi');
let deviceToken = '';
const model = {
  repo: null, view: 'changes', checked: new Set(), activeFile: '',
  commits: [], revision: null, historyLoaded: false, hasMore: false,
  busy: false,
};

function make(tag, className, content) {
  const element = document.createElement(tag);
  if (className) element.className = className;
  if (content !== undefined) element.textContent = content;
  return element;
}

async function api(endpoint, options = {}) {
  const { repo = model.repo?.path, params = {}, payload, signal } = options;
  const query = new URLSearchParams({ repo, ...params });
  const headers = {};
  if (deviceToken) headers['X-Requested-With'] = 'GitWorkbench ' + deviceToken;
  const request = { headers, signal };
  if (payload !== undefined) {
    headers['Content-Type'] = 'application/json';
    request.method = 'POST';
    request.body = JSON.stringify(payload);
  }
  const response = await fetch(prefix + '/api/' + endpoint + '?' + query, request);
  const data = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(data.error || '请求失败 (' + response.status + ')');
  return data;
}

function notice(message = '', isError = false) {
  const target = node('notice');
  target.hidden = !message;
  target.textContent = message;
  target.dataset.error = String(isError);
}

function setBusy(busy) {
  model.busy = busy;
  node('refresh').disabled = busy || !model.repo;
  node('open-repo').disabled = busy;
  node('branch').disabled = busy || !model.repo?.branches.length;
  node('more-history').disabled = busy;
  updateRemoteActions();
  syncSelectionRows();
  updateSelection();
}

function updateSelection() {
  const count = model.checked.size;
  const total = model.repo?.changes.length ?? 0;
  const selectAll = node('select-all');
  selectAll.checked = total > 0 && count === total;
  selectAll.indeterminate = count > 0 && count < total;
  selectAll.disabled = model.busy || !total;
  node('selection-label').textContent = total ? '已选 ' + count + ' / ' + total + ' 个文件' : '要提交的文件';
  node('commit').disabled = model.busy || !count || !node('summary').value.trim() || !!model.repo?.inProgress;
  node('commit').textContent = model.repo ? '提交到 ' + (model.repo.branch || 'HEAD') : '提交';
}

function syncSelectionRows() {
  for (const input of node('items').querySelectorAll('input[type="checkbox"]')) {
    input.checked = model.checked.has(input.value);
    input.disabled = model.busy;
  }
}

function option(label, value = label) {
  const element = make('option', '', label);
  element.value = value;
  return element;
}

function renderRepo() {
  const repo = model.repo;
  node('repo-name').textContent = repo?.name || '打开仓库';
  node('status-text').textContent = repo?.branch || (repo ? '已打开仓库' : '未打开仓库');
  node('status-indicator').dataset.open = String(!!repo);
  node('status-path').textContent = repo?.path || '';
  node('status-path').title = repo?.path || '';
  const select = node('branch');
  select.replaceChildren(...(repo?.branches ?? []).map((name) => option(name)));
  if (repo && !repo.branches.includes(repo.branch)) {
    const detached = option(repo.branch || '无分支', '');
    detached.disabled = true;
    select.prepend(detached);
    select.value = '';
  } else if (repo) {
    select.value = repo.branch;
  } else {
    select.append(option('选择分支'));
  }
  node('change-count').textContent = repo?.changes.length ?? '';
  node('change-count').hidden = !repo;
  for (const id of ['summary', 'description', 'author-name', 'author-email']) node(id).disabled = !repo;
  setBusy(model.busy);
}

function renderView() {
  const history = model.view === 'history';
  node('changes-tab').setAttribute('aria-selected', String(!history));
  node('history-tab').setAttribute('aria-selected', String(history));
  node('changes-tab').tabIndex = history ? -1 : 0;
  node('history-tab').tabIndex = history ? 0 : -1;
  node('sidebar-panel').setAttribute('aria-labelledby', history ? 'history-tab' : 'changes-tab');
  node('list-heading').hidden = history;
  node('commit-form').hidden = history;
  node('more-history').hidden = !history || !model.hasMore;
  node('items').setAttribute('aria-label', history ? '提交列表' : '改动文件');
  if (history) renderHistory();
  else renderChanges();
}

function showEmpty(title, message, canOpen = false) {
  const card = make('div', 'empty');
  const icon = make('div', 'empty-icon', canOpen ? '⌘' : '⊟');
  icon.setAttribute('aria-hidden', 'true');
  card.append(icon, make('h2', '', title), make('p', '', message));
  if (canOpen) {
    const button = make('button', 'primary', '打开仓库');
    button.type = 'button';
    button.addEventListener('click', showDialog);
    card.append(button);
  }
  node('preview').replaceChildren(card);
}

function header(title, caption, isDiff = false) {
  node('detail-title').textContent = title;
  node('detail-caption').textContent = caption;
  node('file-type').hidden = !isDiff;
}

function setActiveRow(container, id) {
  const previous = container.querySelector('.selected');
  const target = id ? container.querySelector('[data-key="' + CSS.escape(id) + '"]') : null;
  if (previous === target) return;
  if (previous) {
    previous.classList.remove('selected');
    previous.querySelector('button')?.setAttribute('aria-pressed', 'false');
  }
  if (target) {
    target.classList.add('selected');
    target.querySelector('button')?.setAttribute('aria-pressed', 'true');
  }
}

function changeCode(code) {
  if (code === '??') return ['?', '未追踪'];
  const letter = code.trim()[0];
  return [letter, { A: '新增', M: '修改', D: '删除', T: '类型变更', U: '冲突' }[letter] || code];
}

function renderChanges() {
  const items = node('items');
  const changes = model.repo?.changes ?? [];
  const fragment = document.createDocumentFragment();
  for (const { path, code } of changes) {
    const row = make('div', 'item');
    row.dataset.key = path;
    const check = document.createElement('input');
    check.type = 'checkbox';
    check.value = path;
    check.checked = model.checked.has(path);
    check.disabled = model.busy;
    check.setAttribute('aria-label', '选择 ' + path);
    check.addEventListener('change', () => {
      if (check.checked) model.checked.add(path);
      else model.checked.delete(path);
      updateSelection();
    });
    const button = make('button', 'row-action');
    button.type = 'button';
    button.title = path;
    button.setAttribute('aria-pressed', 'false');
    const [codeLetter, label] = changeCode(code);
    const tag = make('span', 'change-tag', codeLetter);
    tag.dataset.code = codeLetter;
    tag.title = label;
    button.append(make('span', 'row-name', path), tag);
    button.addEventListener('click', () => selectWorkingFile(path));
    row.append(check, button);
    fragment.append(row);
  }
  if (!changes.length) {
    fragment.append(make('p', 'list-empty', model.repo ? '没有未提交的改动。' : '打开仓库后显示改动文件。'));
  }
  items.replaceChildren(fragment);
  setActiveRow(items, model.activeFile);
  updateSelection();
}

function showWorkingView() {
  if (!model.repo) {
    header('工作区', '打开一个现有 Git 仓库');
    showEmpty('打开本地仓库', '查看文件改动、切换分支或浏览提交历史。', true);
    return;
  }
  const file = model.repo.changes.find(({ path }) => path === model.activeFile) ?? model.repo.changes[0];
  if (file) {
    selectWorkingFile(file.path);
  } else {
    header('工作区', model.repo.branch);
    showEmpty('工作区干净', '当前分支没有待提交的改动。');
  }
}

function selectWorkingFile(path) {
  model.activeFile = path;
  setActiveRow(node('items'), path);
  header(path, '工作区改动 · ' + model.repo.branch, true);
  loadDiff(path);
}

function formatDate(date) {
  const parsed = new Date(date);
  return Number.isNaN(parsed.getTime()) ? date : parsed.toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'short' });
}

function renderHistory() {
  const items = node('items');
  const fragment = document.createDocumentFragment();
  for (const revision of model.commits) {
    const row = make('div', 'item');
    row.dataset.key = revision.id;
    const button = make('button', 'row-action');
    button.type = 'button';
    button.title = revision.subject;
    button.setAttribute('aria-pressed', 'false');
    const block = make('span', 'row-block');
    block.append(make('span', 'row-name', revision.subject || '无提交标题'));
    block.append(make('span', 'row-meta', [revision.short, revision.author, formatDate(revision.date)].join(' · ')));
    button.append(block);
    button.addEventListener('click', () => selectRevision(revision));
    row.append(button);
    fragment.append(row);
  }
  if (!model.commits.length) {
    const instruction = !model.repo ? '打开仓库后显示提交。' : (model.historyLoaded ? '当前分支还没有提交。' : '正在读取提交历史…');
    fragment.append(make('p', 'list-empty', instruction));
  }
  items.replaceChildren(fragment);
  setActiveRow(items, model.revision?.id);
}

let historyRequest = null;

async function loadHistory(append = false) {
  if (!model.repo) {
    header('提交历史', '打开一个现有 Git 仓库');
    showEmpty('打开本地仓库', '打开仓库后可以查看当前分支的提交。', true);
    return;
  }
  historyRequest?.abort();
  const controller = new AbortController();
  historyRequest = controller;
  node('more-history').disabled = true;
  try {
    const commits = await api('history', {
      params: { offset: append ? model.commits.length : 0 }, signal: controller.signal,
    });
    if (controller.signal.aborted) return;
    model.commits = append ? [...model.commits, ...commits] : commits;
    model.historyLoaded = true;
    model.hasMore = commits.length === 50;
    renderView();
    if (!append) {
      if (model.commits.length) selectRevision(model.commits[0]);
      else {
        header('提交历史', model.repo.branch);
        showEmpty('还没有提交', '提交第一个改动后，可以在这里查看记录。');
      }
    }
  } catch (error) {
    if (!controller.signal.aborted) {
      if (append) notice(error.message, true);
      else showEmpty('无法读取提交历史', error.message);
    }
  } finally {
    if (historyRequest === controller) {
      historyRequest = null;
      node('more-history').disabled = model.busy;
    }
  }
}

function showRevisionPanel(visible) {
  node('review-area').classList.toggle('has-files', visible);
  node('revision-files').hidden = !visible;
  node('revision-path').hidden = true;
  node('revision-body').hidden = true;
  node('revision-file-list').replaceChildren();
}

function renderRevisionFiles(files, revision) {
  const list = node('revision-file-list');
  const fragment = document.createDocumentFragment();
  for (const { path, code } of files) {
    const row = make('li', 'revision-item');
    row.dataset.key = path;
    const button = make('button', '');
    button.type = 'button';
    button.title = path;
    button.setAttribute('aria-pressed', 'false');
    const [letter, label] = changeCode(code);
    const status = make('span', 'change-tag', letter);
    status.dataset.code = letter;
    status.title = label;
    status.setAttribute('aria-label', label);
    button.append(make('span', '', path), status);
    button.addEventListener('click', () => selectRevisionFile(path, revision.id));
    row.append(button);
    fragment.append(row);
  }
  list.replaceChildren(fragment);
  node('revision-file-count').textContent = files.length + ' 个变更文件';
}

function selectRevisionFile(path, revision, delay) {
  setActiveRow(node('revision-file-list'), path);
  const title = node('revision-path');
  title.hidden = false;
  title.textContent = path;
  title.title = path;
  node('file-type').hidden = false;
  loadDiff(path, revision, delay);
}

function selectRevision(revision) {
  model.revision = revision;
  setActiveRow(node('items'), revision.id);
  showRevisionPanel(true);
  node('revision-file-count').textContent = '正在读取文件…';
  header(revision.subject || '无提交标题', [revision.author, formatDate(revision.date), revision.short].join(' · '));
  showEmpty('正在读取提交', '正在获取此提交改动的文件。');
  requestPreview('revision', { revision: revision.id }, ({ files, body }) => {
    const details = node('revision-body');
    details.textContent = body;
    details.hidden = !body;
    renderRevisionFiles(files, revision);
    if (!files.length) {
      showEmpty('没有改动文件', '此提交的文件内容没有变化。');
      return;
    }
    selectRevisionFile(files[0].path, revision.id, 0);
  }, (error) => {
    node('revision-file-count').textContent = '无法读取文件';
    showEmpty('无法读取提交', error.message);
  });
}

function diffLine(oldLine, newLine, content, kind) {
  const row = make('div', 'diff-line' + (kind ? ' ' + kind : ''));
  const maxLineLength = 4096;
  const code = make('code', '', content.slice(0, maxLineLength));
  if (content.length > maxLineLength) {
    const expand = make('button', 'secondary diff-expand-line', '展开长行');
    expand.type = 'button';
    expand.addEventListener('click', () => { code.textContent = content; });
    code.append('… ', expand);
  }
  row.append(make('span', '', oldLine), make('span', '', newLine), code);
  return row;
}

function renderDiff(patch, truncated) {
  if (!patch && !truncated) {
    showEmpty('没有文本差异', '此文件可能为空，或工作区内容与提交中的内容相同。');
    return;
  }
  const pageSize = 300;
  const maxLines = 3500;
  const text = patch.endsWith('\n') ? patch.slice(0, -1) : patch;
  const lines = text ? text.split('\n', maxLines + 1) : [];
  const available = Math.min(lines.length, maxLines);
  const capped = truncated || lines.length > maxLines;
  const table = make('div', 'diff');
  const controls = make('div', 'diff-controls');
  const progress = make('span', '');
  progress.setAttribute('role', 'status');
  const more = make('button', 'secondary', '显示更多');
  more.type = 'button';
  controls.append(progress, more);

  let shown = 0;
  let oldLine = 0;
  let newLine = 0;
  let hunk = false;
  function appendPage() {
    const end = Math.min(available, shown + pageSize);
    const rows = document.createDocumentFragment();
    while (shown < end) {
      const line = lines[shown++];
      const match = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
      if (match || line.startsWith('@@')) {
        oldLine = Number(match?.[1] ?? 0);
        newLine = Number(match?.[2] ?? 1);
        hunk = true;
        rows.append(diffLine('', '', line, 'hunk'));
      } else if (hunk && line.startsWith('+')) {
        rows.append(diffLine('', newLine++, line, 'added'));
      } else if (hunk && line.startsWith('-')) {
        rows.append(diffLine(oldLine++, '', line, 'removed'));
      } else if (hunk && line.startsWith(' ')) {
        rows.append(diffLine(oldLine++, newLine++, line));
      } else {
        rows.append(diffLine('', '', line, 'metadata'));
      }
    }
    table.append(rows);
    progress.textContent = shown < available ? '已显示 ' + shown + ' / ' + available + ' 行'
      : '此 diff 较大，仅显示开头的一部分。';
    more.hidden = shown === available;
    controls.hidden = more.hidden && !capped;
  }
  more.addEventListener('click', appendPage);
  appendPage();
  node('preview').replaceChildren(controls, table);
  node('preview').scrollTo(0, 0);
}

let previewRequest = null;

// A short delay prevents quick file or commit switches from launching Git jobs
// that the user will never see. Also abort any request that already started.
function cancelPreview() {
  if (!previewRequest) return;
  clearTimeout(previewRequest.timer);
  previewRequest.controller.abort();
  previewRequest = null;
}

function requestPreview(endpoint, params, onLoaded, onError, delay = 110) {
  cancelPreview();
  const controller = new AbortController();
  const timer = setTimeout(async () => {
    try {
      const data = await api(endpoint, { params, signal: controller.signal });
      if (!controller.signal.aborted) onLoaded(data);
    } catch (error) {
      if (!controller.signal.aborted) onError(error);
    } finally {
      if (previewRequest?.controller === controller) previewRequest = null;
    }
  }, delay);
  previewRequest = { controller, timer };
}

function loadDiff(file, revision = '', delay) {
  showEmpty('正在读取 diff', '正在比较文件内容。');
  requestPreview('diff', { file, revision },
    ({ patch, truncated }) => renderDiff(patch, truncated),
    (error) => showEmpty('无法读取 diff', error.message), delay);
}

function setView(view) {
  model.view = view;
  historyRequest?.abort();
  historyRequest = null;
  cancelPreview();
  model.revision = null;
  model.commits = [];
  model.hasMore = false;
  model.historyLoaded = false;
  renderView();
  showRevisionPanel(false);
  if (view === 'changes') showWorkingView();
  else loadHistory();
}

function useRepository(repo, fresh = false) {
  const previous = new Set(model.repo?.changes.map(({ path }) => path) ?? []);
  model.checked = new Set(repo.changes.map(({ path }) => path).filter((path) => fresh || !previous.has(path) || model.checked.has(path)));
  if (fresh) model.activeFile = '';
  model.repo = repo;
  renderRepo();
  setView(fresh ? 'changes' : model.view);
}

let directoryListing = null;
let directoryRequest = 0;
let repoDialogSession = 0;
let openingRepo = false;

function renderDirectory(listing) {
  const path = node('directory-path');
  path.textContent = listing.path || '可用目录';
  path.title = listing.path || '';
  node('directory-parent').disabled = !listing.path;
  const entries = node('directory-entries');
  if (entries.contains(document.activeElement)) path.focus();
  const rows = document.createDocumentFragment();
  for (const item of listing.entries) {
    const row = make('li', 'directory-row');
    const entry = make('button', 'directory-entry');
    entry.type = 'button';
    entry.title = item.path;
    const icon = make('span', 'directory-icon');
    icon.setAttribute('aria-hidden', 'true');
    const name = make('span', 'directory-name', item.name);
    entry.append(icon, name, make('span', 'directory-arrow', '›'));
    entry.addEventListener('click', () => loadDirectory(item.path));
    row.append(entry);
    if (item.repository) {
      const open = make('button', 'directory-open', '打开仓库');
      open.type = 'button';
      open.setAttribute('aria-label', '打开仓库 ' + item.name);
      open.addEventListener('click', () => {
        if (openingRepo) return;
        node('repo-path').value = item.path;
        node('repo-form').requestSubmit();
      });
      row.append(open);
    }
    rows.append(row);
  }
  entries.replaceChildren(rows);
}

function directoryStatus(message) {
  const status = node('directory-status');
  status.textContent = message;
  status.hidden = !message;
}

async function loadDirectory(path = '', preserveInput = false) {
  const token = ++directoryRequest;
  const input = node('repo-path');
  const previousValue = input.value;
  node('directory-entries').setAttribute('aria-busy', 'true');
  node('dialog-error').hidden = true;
  directoryStatus('正在读取目录…');
  try {
    const listing = await api('directories', { params: { path } });
    if (token !== directoryRequest || !node('repo-dialog').open) return;
    directoryListing = listing;
    renderDirectory(listing);
    if (input.value === previousValue && (!preserveInput || !previousValue)) {
      input.value = listing.repository ? listing.path : '';
      updateOpenButton();
    }
    if (listing.entries.length) {
      directoryStatus('');
    } else if (!listing.path) {
      directoryStatus('没有可浏览的目录。请在飞牛应用设置中授权目录，然后重启应用。');
    } else if (listing.repository) {
      directoryStatus('当前目录是 Git 仓库，可以直接打开。');
    } else {
      directoryStatus('这个目录里没有子目录。');
    }
  } catch (error) {
    if (token === directoryRequest) directoryStatus(error.message);
  } finally {
    if (token === directoryRequest) node('directory-entries').removeAttribute('aria-busy');
  }
}

function updateOpenButton() {
  node('confirm-open').disabled = openingRepo || !node('repo-path').value.trim();
}

function showDialog() {
  const dialog = node('repo-dialog');
  if (model.busy || dialog.open) return;
  repoDialogSession++;
  openingRepo = false;
  node('repo-path').value = model.repo?.path || '';
  node('dialog-error').hidden = true;
  updateOpenButton();
  dialog.showModal();
  loadDirectory(directoryListing?.path || '', true);
}

node('open-repo').addEventListener('click', showDialog);
node('empty-open').addEventListener('click', showDialog);
node('cancel-open').addEventListener('click', () => node('repo-dialog').close());
node('repo-dialog').addEventListener('close', () => {
  if (!node('repo-dialog').open) {
    repoDialogSession++;
    directoryRequest++;
  }
});
node('directory-roots').addEventListener('click', () => loadDirectory());
node('directory-parent').addEventListener('click', () => loadDirectory(directoryListing?.parent || ''));
node('repo-path').addEventListener('input', updateOpenButton);
node('repo-form').addEventListener('submit', async (event) => {
  event.preventDefault();
  const path = node('repo-path').value.trim();
  if (!path || openingRepo) return;
  const session = repoDialogSession;
  const isCurrent = () => session === repoDialogSession && node('repo-dialog').open;
  openingRepo = true;
  updateOpenButton();
  node('dialog-error').hidden = true;
  try {
    const repo = await api('state', { repo: path });
    if (!isCurrent()) return;
    useRepository(repo, true);
    try { localStorage.setItem('git-workbench/repo', repo.path); } catch { /* Storage can be disabled. */ }
    node('repo-dialog').close();
    notice();
  } catch (error) {
    if (!isCurrent()) return;
    node('dialog-error').textContent = error.message;
    node('dialog-error').hidden = false;
  } finally {
    if (session === repoDialogSession) {
      openingRepo = false;
      updateOpenButton();
    }
  }
});

node('changes-tab').addEventListener('click', () => setView('changes'));
node('history-tab').addEventListener('click', () => setView('history'));
document.querySelector('[role=tablist]').addEventListener('keydown', (event) => {
  if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
  event.preventDefault();
  const view = event.key === 'Home' ? 'changes' : event.key === 'End' ? 'history' : (model.view === 'changes' ? 'history' : 'changes');
  setView(view);
  node(view + '-tab').focus();
});
node('more-history').addEventListener('click', () => loadHistory(true));

node('select-all').addEventListener('change', (event) => {
  model.checked = new Set(event.target.checked ? model.repo.changes.map(({ path }) => path) : []);
  syncSelectionRows();
  updateSelection();
});
node('summary').addEventListener('input', updateSelection);

async function refresh(action, success = '') {
  if (!model.repo || model.busy) return;
  setBusy(true);
  notice();
  try {
    if (action) await action();
    useRepository(await api('state'));
    if (model.repo.inProgress) notice('仓库正在进行合并、变基或其他 Git 操作，请先在终端处理。', true);
    else if (success) notice(success);
  } catch (error) {
    notice(error.message, true);
    renderRepo();
  } finally {
    setBusy(false);
  }
}

node('refresh').addEventListener('click', () => refresh());
node('branch').addEventListener('change', (event) => {
  const branch = event.target.value;
  refresh(() => api('switch', { payload: { branch } }), '已切换到 ' + branch);
});
node('commit-form').addEventListener('submit', (event) => {
  event.preventDefault();
  const payload = {
    paths: [...model.checked], summary: node('summary').value.trim(),
    body: node('description').value, name: node('author-name').value.trim(),
    email: node('author-email').value.trim(),
  };
  refresh(async () => {
    try {
      await api('commit', { payload });
    } catch (error) {
      if (/identity unknown|unable to auto-detect email/i.test(error.message)) node('identity').open = true;
      throw error;
    }
    node('summary').value = '';
    node('description').value = '';
  }, '提交已创建');
});

function canPush(repo) {
  return !!repo?.hasCommit && repo.branches.includes(repo.branch);
}

function updateRemoteActions() {
  const repo = model.repo;
  const setup = node('remote-setup');
  const push = node('remote-push');
  setup.hidden = !!repo?.remote.exists;
  setup.disabled = model.busy || !repo;
  push.hidden = !repo?.remote.exists;
  push.disabled = model.busy || !canPush(repo) || !repo?.remote.url;
  push.title = repo?.remote.url || '当前 origin 需要使用 HTTPS 地址';
}

let remoteMode = '';
let remotePending = false;
const remoteDialog = node('remote-dialog');
const remoteModes = [...document.querySelectorAll('input[name="remote-mode"]')];

function renderRemoteDialog(mode) {
  remoteMode = mode;
  const repo = model.repo;
  const publishing = mode === 'publish';
  const connecting = mode === 'connect';
  node('remote-choices').hidden = mode === 'push';
  for (const choice of remoteModes) {
    choice.checked = choice.value === mode;
    choice.disabled = choice.value === 'publish' && !canPush(repo);
  }
  node('remote-create-fields').hidden = !publishing;
  node('remote-connect-fields').hidden = !connecting;
  node('remote-auth-fields').hidden = connecting;
  node('remote-username-field').hidden = mode !== 'push';
  node('remote-name').required = publishing;
  node('remote-url').required = connecting;
  node('remote-token').required = !connecting;
  node('token-label').textContent = publishing ? 'GitHub 访问令牌（PAT）' : '远程访问令牌';
  node('remote-auth-hint').textContent = publishing ? '令牌仅用于这次创建和推送。' : '令牌仅用于这次推送。';
  node('remote-title').textContent = mode === 'push' ? '推送当前分支' : '发布仓库';
  node('remote-submit').textContent = publishing ? '创建并推送' : connecting ? '连接仓库' : '推送';
  if (publishing) {
    node('remote-context').textContent = '将创建 GitHub 仓库并推送当前分支 ' + repo.branch + '。';
  } else if (connecting) {
    node('remote-context').textContent = canPush(repo) ? '' : '连接后，先创建本地提交再推送。';
  } else {
    node('remote-context').textContent = repo.branch + ' → origin\n' + repo.remote.url;
  }
  node('remote-context').hidden = !node('remote-context').textContent;
}

function openRemoteDialog(mode) {
  const repo = model.repo;
  if (!repo || model.busy) return;
  node('remote-form').reset();
  node('remote-name').value = repo.name.replace(/[^A-Za-z0-9_.-]/g, '-').slice(0, 100);
  node('remote-error').hidden = true;
  renderRemoteDialog(mode);
  remoteDialog.showModal();
  node(mode === 'publish' ? 'remote-name' : mode === 'connect' ? 'remote-url' : 'remote-token').focus();
}

node('remote-setup').addEventListener('click', () => openRemoteDialog(canPush(model.repo) ? 'publish' : 'connect'));
node('remote-push').addEventListener('click', () => openRemoteDialog('push'));
for (const choice of remoteModes) {
  choice.addEventListener('change', () => renderRemoteDialog(choice.value));
}
node('remote-cancel').addEventListener('click', () => remoteDialog.close());
remoteDialog.addEventListener('cancel', (event) => {
  if (remotePending) event.preventDefault();
});
remoteDialog.addEventListener('close', () => {
  node('remote-token').value = '';
});

async function reloadRemoteState() {
  try {
    model.repo.remote = await api('remote');
    renderRepo();
  } catch {
    // Keep the action result visible if the repository cannot be refreshed.
  }
}

node('remote-form').addEventListener('submit', async (event) => {
  event.preventDefault();
  if (remotePending || !model.repo) return;
  const mode = remoteMode;
  const payload = {
    branch: model.repo.branch,
    url: mode === 'connect' ? node('remote-url').value.trim() : model.repo.remote.url,
    name: node('remote-name').value.trim(),
    private: node('remote-private').checked,
    username: mode === 'push' ? node('remote-username').value.trim() : '',
    token: mode === 'connect' ? '' : node('remote-token').value.trim(),
  };
  node('remote-token').value = '';
  node('remote-error').hidden = true;
  node('remote-submit').disabled = true;
  node('remote-cancel').disabled = true;
  node('remote-choices').disabled = true;
  remotePending = true;
  setBusy(true);
  notice();
  try {
    await api(mode, { payload });
    await reloadRemoteState();
    remoteDialog.close();
    const message = mode === 'connect' ? '已连接远程仓库' : mode === 'publish' ? 'GitHub 仓库已创建，当前分支已推送' : '当前分支已推送';
    notice(message);
  } catch (error) {
    await reloadRemoteState();
    if (mode === 'publish' && model.repo.remote.url) renderRemoteDialog('push');
    node('remote-error').textContent = error.message;
    node('remote-error').hidden = false;
  } finally {
    remotePending = false;
    node('remote-submit').disabled = false;
    node('remote-cancel').disabled = false;
    node('remote-choices').disabled = false;
    setBusy(false);
  }
});

function restoreRepository() {
  try {
    const last = localStorage.getItem('git-workbench/repo');
    if (last) api('state', { repo: last }).then((repo) => {
      if (!model.repo && !node('repo-dialog').open) useRepository(repo, true);
    }).catch(() => {});
  } catch { /* Storage can be disabled. */ }
}

function browserToken() {
  const key = 'git-workbench/browser';
  try {
    const stored = localStorage.getItem(key);
    if (/^[0-9a-f]{64}$/.test(stored)) return stored;
  } catch { /* Use the same token while this page is open. */ }
  const bytes = crypto.getRandomValues(new Uint8Array(32));
  const token = Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('');
  try { localStorage.setItem(key, token); } catch { /* Browser storage is optional. */ }
  return token;
}

async function checkBrowserAccess() {
  const check = node('check-access');
  check.disabled = true;
  node('access-status').textContent = '正在检查飞牛访问权限…';
  try {
    if (!deviceToken) deviceToken = browserToken();
    const access = await api('access');
    if (access.authorized) {
      node('browser-access').hidden = true;
      node('workbench').hidden = false;
      restoreRepository();
      return;
    }
    node('browser-code').value = access.code.match(/.{4}/g).join('-');
    node('access-instructions').hidden = false;
    node('access-status').textContent = '当前飞牛版本需要对这个浏览器确认一次。';
    check.textContent = '我已授权，打开应用';
  } catch (error) {
    node('access-status').textContent = error.message || '无法检查浏览器授权。';
    check.textContent = '重试';
  } finally {
    check.disabled = false;
  }
}

node('check-access').addEventListener('click', checkBrowserAccess);
node('copy-code').addEventListener('click', async () => {
  const field = node('browser-code');
  field.select();
  let copied = false;
  try {
    if (navigator.clipboard) {
      await navigator.clipboard.writeText(field.value);
      copied = true;
    }
  } catch { /* Continue with the selection when clipboard access is denied. */ }
  if (!copied) copied = document.execCommand('copy');
  node('access-status').textContent = copied ? '授权码已复制。' : '授权码已选中，可手动复制。';
});

renderRepo();
renderView();
if (legacyEntry) {
  node('workbench').hidden = true;
  node('browser-access').hidden = false;
  checkBrowserAccess();
} else {
  restoreRepository();
}
