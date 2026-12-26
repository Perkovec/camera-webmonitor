'use strict';

const grid = document.querySelector('main');
const message = document.querySelector('#message');
const fullscreen = document.querySelector('#fullscreen');
const kiosk = new URLSearchParams(location.search).get('kiosk') === '1';
document.body.classList.toggle('kiosk', kiosk);
const tiles = [];
let columns = 1;
let selected = null;

function clock() {
  const now = new Date();
  document.querySelector('time').textContent = now.toLocaleTimeString('ru-RU');
  document.querySelector('#date').textContent = now.toLocaleDateString('ru-RU', {
    weekday: 'short', day: 'numeric', month: 'long'
  });
}

function layout() {
  if (!tiles.length) return;
  // Maximise visible 16:9 video area without cropping the edges.
  let best = 0;
  for (let n = 1; n <= tiles.length; n++) {
    const rows = Math.ceil(tiles.length / n);
    const size = Math.min(grid.clientWidth / n, grid.clientHeight / rows * 16 / 9);
    if (size > best) {
      best = size;
      columns = n;
    }
  }
  grid.style.gridTemplateColumns = 'repeat(' + columns + ', minmax(0, 1fr))';
  grid.style.gridTemplateRows = 'repeat(' + Math.ceil(tiles.length / columns) + ', minmax(0, 1fr))';
}

function select(tile) {
  const previous = selected;
  if (previous) previous.setAttribute('aria-pressed', 'false');
  selected = tile;
  if (tile) tile.setAttribute('aria-pressed', 'true');
  document.body.classList.toggle('single', !!tile);
  layout();
  (tile || previous).focus();
}

function updateStatus(tile, state, text) {
  tile.dataset.state = state;
  tile.querySelector('.signal span').textContent = text;
  const live = tiles.filter(t => t.dataset.state === 'live').length;
  document.querySelector('#summary').textContent = live + ' из ' + tiles.length + ' в сети';
}

// go2rtc sends a JSON message with the exact codec, then fragmented MP4.
// Keep only a short buffer and jump to live video if the TV falls behind.
function openMSE(video, url, fail) {
  const codecs = ['avc1.42E01F', 'avc1.640029', 'avc1.640033', 'hvc1.1.6.L153.B0']
    .filter(codec => MediaSource.isTypeSupported('video/mp4; codecs="' + codec + '"'));
  if (!codecs.length) throw new Error('Unsupported codec');
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
  const socket = new WebSocket(url);
  const source = new MediaSource();
  const objectURL = URL.createObjectURL(source);
  const queue = [];
  let buffer;
  let closed = false;
  let requested = false;
  function pump() {
    if (closed || !buffer || buffer.updating) return;
    try {
      const ranges = buffer.buffered;
      if (ranges.length) {
        const end = ranges.end(ranges.length - 1);
        if (end - video.currentTime > 2) video.currentTime = end - 0.4;
        if (video.currentTime - ranges.start(0) > 10) {
          buffer.remove(0, video.currentTime - 4);
          return;
        }
      }
      if (queue.length) buffer.appendBuffer(queue.shift());
    } catch { fail(); }
  }
  function negotiate() {
    // Both open events can be queued before either handler runs.
    if (closed || requested) return;
    if (socket.readyState === WebSocket.OPEN && source.readyState === 'open') {
      requested = true;
      socket.send(JSON.stringify({type: 'mse', value: codecs.join(',')}));
    }
  }
  socket.binaryType = 'arraybuffer';
  socket.onopen = negotiate;
  source.onsourceopen = negotiate;
  socket.onclose = socket.onerror = fail;
  socket.onmessage = event => {
    try {
      if (typeof event.data === 'string') {
        const msg = JSON.parse(event.data);
        if (msg.type === 'error') return fail();
        if (msg.type !== 'mse') return;
        buffer = source.addSourceBuffer(msg.value);
        buffer.onupdateend = pump;
        buffer.onerror = fail;
      } else {
        if (queue.length >= 90) return fail();
        queue.push(event.data);
        pump();
      }
    } catch { fail(); }
  };
  video.src = objectURL;
  return () => {
    closed = true;
    socket.onclose = socket.onerror = socket.onmessage = null;
    socket.close();
    URL.revokeObjectURL(objectURL);
  };
}

// The server sends an ICE-lite offer for the camera's native video codec.
// Only SDP travels over this socket. The browser initiates the UDP checks.
function openWebRTC(video, path, fail, unsupported) {
  const url = new URL(path, location.href);
  url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const pc = new RTCPeerConnection({iceServers: []});
  const socket = new WebSocket(url);
  let closed = false;
  pc.ontrack = event => {
    if (closed) return;
    video.srcObject = new MediaStream([event.track]);
    video.play().catch(fail);
  };
  pc.onconnectionstatechange = () => {
    if (pc.connectionState === 'failed' || pc.connectionState === 'disconnected') fail();
  };
  socket.onerror = socket.onclose = fail;
  socket.onmessage = async event => {
    try {
      const offer = JSON.parse(event.data);
      if (offer.error) return fail();
      const codec = offer.sdp.includes('H265/90000') ? 'H.265' : 'H.264';
      await pc.setRemoteDescription(offer);
      const answer = await pc.createAnswer();
      if (closed) return;
      if (/^m=video 0 /m.test(answer.sdp) || !answer.sdp.includes('a=recvonly')) {
        return unsupported('Браузер не поддерживает ' + codec + ' в WebRTC');
      }
      await pc.setLocalDescription(answer);
      if (!closed) socket.send(JSON.stringify(answer));
    } catch { fail(); }
  };
  return () => {
    closed = true;
    socket.onclose = socket.onerror = socket.onmessage = null;
    socket.close();
    pc.close();
    video.srcObject = null;
  };
}

function playCamera(tile, camera, config) {
  const base = camera.webrtc ? null : new URL(config.go2rtc);
  const video = tile.querySelector('video');
  const auto = config.mode === 'auto';
  let mse = !camera.webrtc && (auto ? base.origin === location.origin && !!window.MediaSource : config.mode === 'mse');
  let delay = 1000;
  function connect() {
    let dispose;
    let stopped = false;
    let previous = 0;
    let progress = Date.now();
    const watchdog = setInterval(() => {
      if (video.currentTime > previous && video.readyState >= 2) {
        previous = video.currentTime;
        progress = Date.now();
        delay = 1000;
        if (tile.dataset.state !== 'live') updateStatus(tile, 'live', '');
      } else if (Date.now() - progress >= (previous > 0 ? 4000 : 12000)) {
        retry();
      }
    }, 1000);
    function stop() {
      if (stopped) return;
      stopped = true;
      clearInterval(watchdog);
      video.onerror = null;
      if (dispose) dispose();
      video.removeAttribute('src');
      video.load();
    }
    function unsupported(text) {
      stop();
      updateStatus(tile, 'offline', text);
    }
    function retry() {
      if (stopped) return;
      stop();
      if (auto && mse) {
        updateStatus(tile, 'loading', 'Переподключение…');
        mse = false;
        setTimeout(connect, 0);
        return;
      }
      updateStatus(tile, 'offline', 'Нет сигнала · переподключение');
      setTimeout(connect, delay);
      delay = Math.min(delay * 2, 15000);
    }
    video.muted = true;
    video.onerror = retry;
    try {
      if (camera.webrtc) {
        if (!window.RTCPeerConnection) return unsupported('Браузер не поддерживает WebRTC');
        dispose = openWebRTC(video, camera.webrtc, retry, unsupported);
        return;
      }
      const url = new URL(mse ? 'api/ws' : 'api/stream.mp4', base);
      url.searchParams.set('src', camera.stream);
      // Keep an unlimited MP4 response even with a kiosk-specific User-Agent.
      if (!mse) url.searchParams.set('duration', '0');
      if (location.protocol === 'https:' && url.protocol === 'http:') {
        clearInterval(watchdog);
        updateStatus(tile, 'offline', 'Нужен HTTPS для go2rtc');
        return;
      }
      if (mse) dispose = openMSE(video, url, retry);
      else video.src = url.href;
      video.play().catch(retry);
    } catch { retry(); }
  }
  connect();
}

async function start() {
  let config;
  try {
    const response = await fetch('/api/cameras', {cache: 'no-store'});
    if (!response.ok) throw new Error('Config unavailable');
    config = await response.json();
  } catch {
    message.textContent = 'Список камер недоступен. Повтор через 5 секунд…';
    setTimeout(start, 5000);
    return;
  }
  message.hidden = true;
  for (const camera of config.cameras) {
    const tile = document.querySelector('template').content.firstElementChild.cloneNode(true);
    tile.querySelector('b').textContent = camera.name;
    tile.onclick = () => select(selected === tile ? null : tile);
    grid.appendChild(tile);
    tiles.push(tile);
  }
  layout();
  for (const [i, tile] of tiles.entries()) {
    updateStatus(tile, 'loading', 'Подключение…');
    playCamera(tile, config.cameras[i], config);
  }
  tiles[0].focus();
}

fullscreen.hidden = !document.fullscreenEnabled;
fullscreen.onclick = () => {
  if (document.fullscreenElement) document.exitFullscreen();
  else document.documentElement.requestFullscreen().catch(() => {});
};
document.addEventListener('fullscreenchange', () => {
  const label = document.fullscreenElement ? 'Выйти из полноэкранного режима' : 'На весь экран';
  fullscreen.title = label + ' (F)';
  fullscreen.setAttribute('aria-label', label);
});
document.addEventListener('pointerdown', () => document.body.classList.remove('keys'));
document.addEventListener('keydown', event => {
  if (!tiles.length) return;
  const key = event.key;
  if (key === 'f' || key === 'F') return fullscreen.click();
  if (selected && ['Escape', 'Backspace', 'BrowserBack', 'GoBack'].includes(key)) {
    event.preventDefault();
    select(null);
    return;
  }
  if (key === 'Tab') document.body.classList.add('keys');
  if (!key.startsWith('Arrow')) return;
  event.preventDefault();
  document.body.classList.add('keys');
  const index = tiles.indexOf(document.activeElement);
  if (!selected && !kiosk && !fullscreen.hidden && key === 'ArrowUp' && index < columns) {
    fullscreen.focus();
    return;
  }
  const step = {ArrowLeft: -1, ArrowRight: 1, ArrowUp: -columns, ArrowDown: columns}[key];
  const next = index < 0 ? 0 : Math.max(0, Math.min(tiles.length - 1, index + step));
  if (selected) select(tiles[next]);
  else tiles[next].focus();
});
window.addEventListener('resize', layout);
clock();
setInterval(clock, 1000);
start();
