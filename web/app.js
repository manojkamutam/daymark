const $ = (id) => document.getElementById(id);
const monthPicker = $('monthPicker');
const tbody = $('timesheetBody');
let monthData = null;
let toastTimer;

const today = new Date();
monthPicker.value = `${today.getFullYear()}-${String(today.getMonth() + 1).padStart(2, '0')}`;
updateExportLinks();

function updateExportLinks() {
  const month = encodeURIComponent(monthPicker.value);
  $('exportExcel').href = `/api/month/export?month=${month}&format=xlsx`;
  $('exportPDF').href = `/api/month/export?month=${month}&format=pdf`;
}

function duration(minutes, compact = false) {
  const sign = minutes < 0 ? '−' : '';
  const absolute = Math.abs(minutes);
  const hours = Math.floor(absolute / 60);
  const mins = absolute % 60;
  if (compact) return `${sign}${hours}h ${String(mins).padStart(2, '0')}m`;
  if (mins === 0) return `${sign}${hours}h`;
  return `${sign}${hours}h ${String(mins).padStart(2, '0')}m`;
}

function escapeHTML(value) {
  return String(value).replace(/[&<>"']/g, (char) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
  })[char]);
}

async function loadMonth() {
  if (!monthPicker.value) return;
  tbody.innerHTML = '<tr><td class="loading-cell" colspan="8"><span class="spinner"></span> Loading your timesheet…</td></tr>';
  try {
    const response = await fetch(`/api/month?month=${encodeURIComponent(monthPicker.value)}`);
    const payload = await response.json();
    if (!response.ok) throw new Error(payload.error || 'Could not load timesheet');
    monthData = payload;
    renderSummary(payload);
    renderDays(payload);
  } catch (error) {
    tbody.innerHTML = `<tr><td class="loading-cell" colspan="8">${escapeHTML(error.message)}</td></tr>`;
    showToast(error.message, true);
  }
}

function renderSummary(data) {
  $('expectedValue').textContent = duration(data.expected_minutes);
  $('actualValue').textContent = duration(data.actual_minutes);
  $('balanceValue').textContent = duration(data.balance_minutes);
  $('averageValue').textContent = duration(data.average_minutes);
  $('eligibleDays').textContent = `${data.eligible_days} ${data.eligible_days === 1 ? 'day' : 'days'}`;
  $('remainingDays').textContent = data.remaining_working_days;
  $('requiredPace').textContent = data.remaining_working_days
    ? duration(data.required_daily_minutes)
    : (data.balance_minutes >= 0 ? 'On target' : '—');

  const balance = $('balanceValue');
  balance.classList.toggle('negative', data.balance_minutes < 0);
  balance.classList.toggle('positive', data.balance_minutes > 0);
  $('balanceTag').textContent = data.balance_minutes < 0 ? 'Behind' : data.balance_minutes > 0 ? 'Ahead' : 'On target';
  $('balanceTag').className = `metric-tag ${data.balance_minutes < 0 ? 'tag-negative' : data.balance_minutes > 0 ? 'tag-positive' : 'soft-green'}`;
  $('balanceCaption').textContent = `As of ${formatDate(data.today)}`;

  if (data.eligible_days === 0) {
    $('paceTitle').textContent = 'Your month is ready';
    $('paceDescription').textContent = 'Working-day totals will build as this month progresses.';
  } else if (data.balance_minutes >= 0) {
    $('paceTitle').textContent = 'You’re on track this month';
    $('paceDescription').textContent = `Your average is ${duration(data.average_minutes)} per working day. Keep it going.`;
  } else {
    $('paceTitle').textContent = 'A little catch-up will put you back on track';
    $('paceDescription').textContent = data.remaining_working_days
      ? `You’re ${duration(-data.balance_minutes)} behind. Aim for ${duration(data.required_daily_minutes)} each remaining workday.`
      : `You’re ${duration(-data.balance_minutes)} below your target for this month.`;
  }
  $('tableSummary').textContent = `${data.eligible_days} working ${data.eligible_days === 1 ? 'day' : 'days'} counted · 9 hours expected per day`;
}

function formatDate(dateText) {
  const date = new Date(`${dateText}T12:00:00`);
  return new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric' }).format(date);
}

function renderDays(data) {
  const fragment = document.createDocumentFragment();
  for (const day of data.days) {
    const row = document.createElement('tr');
    const isWork = day.day_type === 'work';
    const isEditable = !day.is_future;
    row.className = `${isWork ? '' : 'off-row'} ${day.is_today ? 'today-row' : ''}`.trim();
    row.dataset.future = String(day.is_future);
    const typeOptions = [
      ['work', 'Working day'], ['week_off', 'Week off'], ['holiday', 'Holiday'], ['leave', 'Leave']
    ].map(([value, label]) => `<option value="${value}" ${day.day_type === value ? 'selected' : ''}>${label}</option>`).join('');
    const balanceClass = day.balance_minutes < 0 ? 'negative' : day.balance_minutes > 0 ? 'positive' : 'neutral';
    const balanceText = day.expected_minutes ? duration(day.balance_minutes, true) : '—';
    row.innerHTML = `
      <td class="date-cell"><span class="date-main">${formatDate(day.date)}</span><span class="date-weekday">${escapeHTML(day.weekday.slice(0, 3))}</span>${day.is_today ? '<span class="today-pill">TODAY</span>' : ''}</td>
      <td><select class="day-select" aria-label="Day type for ${day.date}" data-field="day_type">${typeOptions}</select></td>
      <td><input class="time-input" type="time" aria-label="In time for ${day.date}" data-field="clock_in" value="${escapeHTML(day.clock_in)}" ${!isEditable || !isWork ? 'disabled' : ''}></td>
      <td><input class="time-input" type="time" aria-label="Out time for ${day.date}" data-field="clock_out" value="${escapeHTML(day.clock_out)}" ${!isEditable || !isWork ? 'disabled' : ''}></td>
      <td><input class="break-input" type="number" min="0" max="1440" step="5" aria-label="Break minutes for ${day.date}" data-field="break_minutes" value="${day.break_minutes}" ${!isEditable || !isWork ? 'disabled' : ''}></td>
      <td class="hours-cell ${day.worked_minutes ? '' : 'empty'}">${day.worked_minutes ? duration(day.worked_minutes, true) : '—'}</td>
      <td class="balance-cell ${balanceClass}">${balanceText}</td>
      <td><button class="save-button" type="button" data-save="${day.date}" aria-label="Save ${day.date}">Save</button></td>`;
    fragment.appendChild(row);
  }
  tbody.replaceChildren(fragment);
}

async function saveDay(button) {
  const row = button.closest('tr');
  const date = button.dataset.save;
  const payload = { date };
  row.querySelectorAll('[data-field]').forEach((field) => {
    payload[field.dataset.field] = field.dataset.field === 'break_minutes' ? Number(field.value || 0) : field.value;
  });
  if ((payload.clock_in && !payload.clock_out) || (!payload.clock_in && payload.clock_out)) {
    showToast('Please enter both an in time and an out time.', true);
    return;
  }
  button.disabled = true;
  button.textContent = '…';
  try {
    const response = await fetch('/api/entry', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload)
    });
    const result = await response.json();
    if (!response.ok) throw new Error(result.error || 'Could not save entry');
    await loadMonth();
    showToast('Timesheet entry saved');
  } catch (error) {
    button.disabled = false;
    button.textContent = 'Save';
    showToast(error.message, true);
  }
}

function showToast(message, isError = false) {
  const toast = $('toast');
  toast.textContent = message;
  toast.classList.toggle('error', isError);
  toast.classList.add('show');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => toast.classList.remove('show'), 2600);
}

tbody.addEventListener('click', (event) => {
  const button = event.target.closest('[data-save]');
  if (button && !button.disabled) saveDay(button);
});

tbody.addEventListener('change', (event) => {
  if (!event.target.matches('.day-select')) return;
  const row = event.target.closest('tr');
  if (!row) return;
  const isWork = event.target.value === 'work';
  row.classList.toggle('off-row', !isWork);
  row.querySelectorAll('[data-field="clock_in"], [data-field="clock_out"], [data-field="break_minutes"]').forEach((field) => {
    field.disabled = !isWork || row.dataset.future === 'true';
    if (!isWork) field.value = field.dataset.field === 'break_minutes' ? '0' : '';
  });
});

$('prevMonth').addEventListener('click', () => shiftMonth(-1));
$('nextMonth').addEventListener('click', () => shiftMonth(1));
monthPicker.addEventListener('change', () => {
  updateExportLinks();
  loadMonth();
});

function shiftMonth(amount) {
  const [year, month] = monthPicker.value.split('-').map(Number);
  const date = new Date(year, month - 1 + amount, 1);
  monthPicker.value = `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}`;
  updateExportLinks();
  loadMonth();
}

loadMonth();
