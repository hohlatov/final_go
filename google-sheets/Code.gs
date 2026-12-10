/** Интерфейс CashCraft в Google Таблице. Скопируйте файл в «Расширения → Apps Script». */
function onOpen() {
  SpreadsheetApp.getUi().createMenu('CashCraft')
    .addItem('Подготовить листы', 'setupSheets')
    .addItem('Адрес API', 'configureAPI')
    .addItem('Регистрация', 'registerUser')
    .addItem('Вход', 'loginUser')
    .addItem('Отправить бюджеты', 'sendBudgets')
    .addItem('Отправить транзакции', 'sendTransactions')
    .addItem('Получить отчёт', 'loadReport')
    .addItem('Включить отправку по флажку', 'enableAutoSend')
    .addToUi();
}

const TX_HEADERS = ['Сумма', 'Категория', 'Описание', 'Дата', 'Статус', 'Отправить'];
const BUDGET_HEADERS = ['Категория', 'Лимит', 'Статус'];
const REPORT_HEADERS = ['Категория', 'Потрачено', 'Операций', 'Лимит', '% бюджета'];

function setupSheets() {
  const ss = SpreadsheetApp.getActive();
  [['Транзакции', TX_HEADERS], ['Бюджеты', BUDGET_HEADERS], ['Отчёт', REPORT_HEADERS]].forEach(([name, headers]) => {
    const sheet = ss.getSheetByName(name) || ss.insertSheet(name);
    if (sheet.getLastRow() === 0) sheet.appendRow(headers);
    sheet.setFrozenRows(1);
    if (name === 'Транзакции') {
      sheet.getRange('D2:D1000').setNumberFormat('yyyy-mm-dd');
      sheet.getRange('F2:F1000').insertCheckboxes();
    }
  });
}

function promptValue(title) {
  const ui = SpreadsheetApp.getUi();
  const result = ui.prompt(title, ui.ButtonSet.OK_CANCEL);
  return result.getSelectedButton() === ui.Button.OK ? result.getResponseText().trim() : null;
}

function configureAPI() {
  const url = promptValue('Публичный HTTPS-адрес Gateway (Apps Script не видит localhost)');
  if (url === null) return;
  if (!/^https:\/\/[^/]+/.test(url)) throw new Error('Укажите адрес, начинающийся с https://');
  const props = PropertiesService.getUserProperties();
  props.setProperty('API_URL', url.replace(/\/+$/, ''));
  props.deleteProperty('TOKEN');
}

// Запрос к API. Ответ 4xx/5xx превращается в ошибку с текстом из {"error": "..."}.
function api(path, method, data, publicRequest) {
  const props = PropertiesService.getUserProperties();
  const base = props.getProperty('API_URL');
  if (!base) throw new Error('Сначала задайте адрес API');
  const options = {method: method || 'get', muteHttpExceptions: true, headers: {}};
  if (!publicRequest) {
    const token = props.getProperty('TOKEN');
    if (!token) throw new Error('Сначала выполните вход');
    options.headers.Authorization = 'Bearer ' + token;
  }
  if (data !== undefined) {
    options.contentType = 'application/json';
    options.payload = JSON.stringify(data);
  }
  const response = UrlFetchApp.fetch(base + path, options);
  const code = response.getResponseCode();
  const result = JSON.parse(response.getContentText() || '{}');
  if (code === 401 && !publicRequest) props.deleteProperty('TOKEN');
  if (code >= 400) throw new Error(code + ': ' + result.error);
  return result;
}

function credentials(register) {
  const login = promptValue('Логин'); if (login === null) return;
  const password = promptValue('Пароль (в таблице не сохраняется)'); if (password === null) return;
  if (register) api('/api/auth/register', 'post', {login, password}, true);
  const result = api('/api/auth/login', 'post', {login, password}, true);
  PropertiesService.getUserProperties().setProperty('TOKEN', result.access_token);
  SpreadsheetApp.getUi().alert('Вход выполнен, токен действует ' + Math.round(result.expires_in / 3600) + ' ч');
}
function registerUser() { credentials(true); }
function loginUser() { credentials(false); }

function sendBudgets() {
  const sheet = SpreadsheetApp.getActive().getSheetByName('Бюджеты');
  if (sheet.getLastRow() < 2) return;
  sheet.getRange(2, 1, sheet.getLastRow() - 1, 2).getValues().forEach((row, i) => {
    if (!row[0]) return;
    try {
      api('/api/budgets', 'post', {category: String(row[0]), limit: Number(row[1])});
      sheet.getRange(i + 2, 3).setValue('сохранено');
    } catch (e) {
      sheet.getRange(i + 2, 3).setValue(e.message);
    }
  });
}

function transaction(row) {
  const date = row[3] instanceof Date
    ? Utilities.formatDate(row[3], SpreadsheetApp.getActive().getSpreadsheetTimeZone(), 'yyyy-MM-dd')
    : String(row[3]);
  return {amount: Number(row[0]), category: String(row[1]), description: String(row[2]), date};
}

// Все строки с суммой и пустым статусом уходят одним запросом в bulk-импорт.
function sendTransactions() {
  const lock = LockService.getDocumentLock();
  if (!lock.tryLock(1000)) throw new Error('Отправка уже выполняется');
  try {
    const sheet = SpreadsheetApp.getActive().getSheetByName('Транзакции');
    if (sheet.getLastRow() < 2) return;
    const records = sheet.getRange(2, 1, sheet.getLastRow() - 1, 6).getValues()
      .map((row, i) => ({row, index: i + 2}))
      .filter(item => item.row[0] !== '' && !item.row[4]);
    if (!records.length) return;
    try {
      const result = api('/api/transactions/bulk?workers=4', 'post', records.map(item => transaction(item.row)));
      const failures = new Map(result.errors.map(err => [err.index, err.error]));
      records.forEach((item, i) => sheet.getRange(item.index, 5)
        .setValue(failures.has(i) ? 'отклонено: ' + failures.get(i) : 'сохранено'));
    } catch (e) {
      // Часть строк могла сохраниться: перед повтором проверьте GET /api/transactions.
      records.forEach(item => sheet.getRange(item.index, 5).setValue('ошибка: ' + e.message));
      throw e;
    }
  } finally {
    lock.releaseLock();
  }
}

function loadReport() {
  const from = promptValue('Начало периода: ГГГГ-ММ-ДД'); if (from === null) return;
  const to = promptValue('Конец периода: ГГГГ-ММ-ДД'); if (to === null) return;
  const result = api('/api/reports/summary?from=' + encodeURIComponent(from) + '&to=' + encodeURIComponent(to));
  const sheet = SpreadsheetApp.getActive().getSheetByName('Отчёт');
  sheet.clearContents();
  sheet.appendRow(REPORT_HEADERS);
  const rows = result.categories.map(c => [c.category, c.total, c.count,
    c.limit === undefined ? '' : c.limit,
    c.budget_used_percent === undefined ? '' : c.budget_used_percent]);
  rows.push(['ИТОГО', result.total, '', result.budget_limit || '', result.budget_limit ? result.budget_used_percent : '']);
  sheet.getRange(2, 1, rows.length, REPORT_HEADERS.length).setValues(rows);
}

function enableAutoSend() {
  ScriptApp.getProjectTriggers()
    .filter(t => t.getHandlerFunction() === 'sendCheckedRow')
    .forEach(t => ScriptApp.deleteTrigger(t));
  ScriptApp.newTrigger('sendCheckedRow').forSpreadsheet(SpreadsheetApp.getActive()).onEdit().create();
}

// Флажок «Отправить» в строке → POST /api/transactions для этой строки.
function sendCheckedRow(event) {
  const range = event.range;
  if (range.getSheet().getName() !== 'Транзакции' || range.getColumn() !== 6 ||
      range.getRow() < 2 || event.value !== 'TRUE') return;
  const lock = LockService.getDocumentLock();
  if (!lock.tryLock(1000)) return;
  try {
    const sheet = range.getSheet();
    const row = sheet.getRange(range.getRow(), 1, 1, 6).getValues()[0];
    if (row[4]) return;
    try {
      const saved = api('/api/transactions', 'post', transaction(row));
      sheet.getRange(range.getRow(), 5).setValue('сохранено, id ' + saved.id);
    } catch (e) {
      sheet.getRange(range.getRow(), 5).setValue(e.message);
    }
  } finally {
    lock.releaseLock();
  }
}
