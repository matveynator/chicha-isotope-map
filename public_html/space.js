'use strict';

const spaceFilters = document.getElementById('space-filters');
if (spaceFilters) initializeSpaceArchive();

function initializeSpaceArchive() {
  const spacecraftSelect = document.getElementById('spacecraft');
  const seriesSelect = document.getElementById('series');
  const fromInput = document.getElementById('space-from');
  const toInput = document.getElementById('space-to');
  const metricSelect = document.getElementById('space-metric');
  const status = document.getElementById('space-status');
  const coverage = document.getElementById('space-coverage');
  const chart = document.getElementById('space-chart');
  const russian = document.documentElement.lang === 'ru';
  const seriesOptions = Array.from(seriesSelect.options);
  const spacecraftNames = new Set(seriesOptions.map(option => option.dataset.spacecraft));
  const model = {socket: null, readingBins: null, from: '', to: '', unit: ''};
  const numberFormat = new Intl.NumberFormat(document.documentElement.lang, {maximumSignificantDigits: 4});
  for (const spacecraftName of spacecraftNames) spacecraftSelect.add(new Option(spacecraftName, spacecraftName));

  function showSeries() {
    model.socket?.close();
    model.socket = null;
    model.readingBins = null;
    chart.hidden = true;
    status.textContent = '';
    const selected = seriesSelect.selectedOptions[0].dataset;
    const first = Date.parse(selected.first);
    const last = Date.parse(selected.last);
    const recent = new Date(Math.max(first, last - 29 * 86400000)).toISOString().slice(0, 10);
    fromInput.min = toInput.min = selected.first;
    fromInput.max = toInput.max = selected.last;
    fromInput.value = recent;
    toInput.value = selected.last;
    const hasCoordinates = selected.located === 'true';
    const locationStatus = russian
      ? (hasCoordinates ? 'Координаты доступны' : 'Координаты отсутствуют')
      : (hasCoordinates ? 'Coordinates available' : 'Coordinates unavailable');
    coverage.textContent = selected.first + ' — ' + selected.last + ' · ' + locationStatus;
  }

  function selectSpacecraft() {
    const matchingOptions = seriesOptions.filter(option => option.dataset.spacecraft === spacecraftSelect.value);
    seriesSelect.replaceChildren(...matchingOptions);
    seriesSelect.selectedIndex = 0;
    showSeries();
  }

  function validateDates() {
    toInput.setCustomValidity(fromInput.value > toInput.value
      ? (russian ? 'Дата окончания должна быть не раньше даты начала.' : 'The end date must be on or after the start date.')
      : '');
    return spaceFilters.reportValidity();
  }

  function showChart() {
    if (!validateDates()) return;
    model.socket?.close();
    model.readingBins = null;
    model.from = fromInput.value;
    model.to = toInput.value;
    model.unit = metricSelect.selectedOptions[0].dataset.unit;
    chart.hidden = true;
    status.textContent = russian ? 'Загрузка измерений…' : 'Loading measurements…';
    const endpoint = new URL('/ws/space', location.href);
    endpoint.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    endpoint.search = new URLSearchParams(new FormData(spaceFilters));
    const socket = new WebSocket(endpoint);
    model.socket = socket;
    socket.addEventListener('message', event => {
      if (model.socket !== socket) return;
      try {
        const reply = JSON.parse(event.data);
        if (!Array.isArray(reply.bins)) throw new Error(reply.error);
        model.readingBins = reply.bins;
        model.socket = null;
        renderChart();
      } catch {
        showFailure();
      }
      socket.close();
    });
    socket.addEventListener('close', () => {
      if (model.socket === socket) showFailure();
    });
  }

  function showFailure() {
    model.socket = null;
    status.textContent = russian ? 'Не удалось прочитать измерения.' : 'Unable to read measurements.';
  }

  function renderChart() {
    if (!model.readingBins) return;
    const populatedBins = model.readingBins.filter(bin => bin.readings > 0);
    if (!populatedBins.length) {
      status.textContent = russian ? 'Нет измерений за выбранный период.' : 'No measurements in this date range.';
      return;
    }
    const maximum = Math.max(...populatedBins.map(bin => bin.max));
    const readings = populatedBins.reduce((count, bin) => count + bin.readings, 0);
    status.textContent = russian
      ? `Замеров ${numberFormat.format(readings)} · максимум ${numberFormat.format(maximum)} ${model.unit}`
      : `${numberFormat.format(readings)} readings · maximum ${numberFormat.format(maximum)} ${model.unit}`;
    chart.hidden = false;
    drawChart(chart, model, numberFormat, maximum);
  }

  spacecraftSelect.addEventListener('change', selectSpacecraft);
  seriesSelect.addEventListener('change', showSeries);
  fromInput.addEventListener('input', () => toInput.setCustomValidity(''));
  toInput.addEventListener('input', () => toInput.setCustomValidity(''));
  spaceFilters.addEventListener('submit', event => { if (!validateDates()) event.preventDefault(); });
  document.getElementById('space-plot').addEventListener('click', showChart);
  window.addEventListener('resize', renderChart);
  selectSpacecraft();
}

function drawChart(chart, model, numberFormat, maximum) {
  const width = chart.clientWidth;
  const height = chart.clientHeight;
  const pixelRatio = window.devicePixelRatio || 1;
  chart.width = width * pixelRatio;
  chart.height = height * pixelRatio;
  const context = chart.getContext('2d');
  context.scale(pixelRatio, pixelRatio);
  context.font = '12px system-ui';
  context.fillStyle = getComputedStyle(chart).color;
  const top = 14;
  const bottom = height - 24;
  const left = Math.ceil(context.measureText(numberFormat.format(maximum)).width) + 10;
  const right = width - 12;
  const plotWidth = right - left;
  const plotHeight = bottom - top;
  const upperBound = maximum || 1;
  for (let tick = 0; tick <= 4; tick++) {
    const ordinate = bottom - tick * plotHeight / 4;
    context.globalAlpha = .22;
    context.fillRect(left, ordinate, plotWidth, 1);
    context.globalAlpha = 1;
    context.fillText(numberFormat.format(tick * upperBound / 4), 0, ordinate + 4);
  }
  const endLabelWidth = context.measureText(model.to).width;
  context.fillText(model.from, left, height - 4);
  context.fillText(model.to, right - endLabelWidth, height - 4);
  context.fillStyle = '#168e99';
  for (let index = 0; index < model.readingBins.length; index++) {
    const bin = model.readingBins[index];
    if (!bin.readings) continue;
    const x = left + index / model.readingBins.length * plotWidth;
    const y = bottom - bin.max / upperBound * plotHeight;
    const range = (bin.max - bin.min) / upperBound * plotHeight;
    context.fillRect(x, y, Math.max(1, plotWidth / model.readingBins.length), Math.max(2, range));
  }
}
