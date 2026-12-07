/** City Grid: one electrical installation, based on the lower-left model in the reference. */
import * as THREE from 'three';
import { OrbitControls } from 'three/addons/controls/OrbitControls.js';

const $ = (id) => document.getElementById(id);
const ui = {
  app: $('app'), canvas: $('scene'), fallback: $('scene-fallback'), inspector: $('inspector'),
  service: $('st-service'), team: $('st-team'), link: $('st-link-text'), gen: $('st-gen'),
  genTrack: $('st-gen-track'), round: $('st-round'), records: $('st-records'), load: $('st-load'),
  firmware: $('st-firmware'), window: $('st-window'), windowBar: $('st-window-bar'),
  sha: $('st-sha'), note: $('st-note'), reset: $('reset-view'), toggle: $('st-toggle'),
  banner: $('gen-banner'), bannerFrom: $('banner-from'), bannerTo: $('banner-to'), bannerName: $('banner-name'),
};
const state = { status: null, feeders: [], selected: null, online: false };
const colors = { ground: 0x709977, groundSide: 0x456f67, deck: 0x88658d, deckTop: 0x9a77a0,
  deckDark: 0x51405b, coil: 0x74909a, coilLight: 0x91acb0, coilDark: 0x456771,
  olive: 0x9da86b, oliveDark: 0x6e804f, copper: 0xb2a078, cyan: 0x38e8ff, plum: 0xd48dda };
const clamp = (v, min, max) => Math.max(min, Math.min(max, v));
const text = (node, value) => { node.textContent = value ?? '—'; };
const mesh = (parent, geometry, material, x = 0, y = 0, z = 0) => {
  const m = new THREE.Mesh(geometry, material);
  m.position.set(x, y, z);
  m.castShadow = true; m.receiveShadow = true;
  parent.add(m); return m;
};
const material = (color, glow = 0) => new THREE.MeshStandardMaterial({
  color, flatShading: true, roughness: 0.82, metalness: 0.08,
  emissive: color, emissiveIntensity: glow,
});
const makeTube = (parent, points, radius, mat) => {
  const curve = new THREE.CatmullRomCurve3(points.map((p) => new THREE.Vector3(...p)));
  mesh(parent, new THREE.TubeGeometry(curve, 36, radius, 6, false), mat);
  return curve;
};

function createModel() {
  const scene = new THREE.Scene();
  scene.background = new THREE.Color(0x000000);
  const camera = new THREE.OrthographicCamera(-5.3, 5.3, 3.8, -3.8, 0.1, 60);
  camera.position.set(5.9, 5.2, 7.5);
  camera.lookAt(0, 1.05, 0);
  const renderer = new THREE.WebGLRenderer({ canvas: ui.canvas, antialias: true, alpha: false });
  renderer.setPixelRatio(Math.min(devicePixelRatio, 1.5));
  renderer.outputColorSpace = THREE.SRGBColorSpace;
  renderer.toneMapping = THREE.ACESFilmicToneMapping;
  renderer.toneMappingExposure = 1.18;
  renderer.shadowMap.enabled = true;
  renderer.shadowMap.type = THREE.PCFSoftShadowMap;
  const ambient = new THREE.AmbientLight(0xb6c9c8, 1.65); scene.add(ambient);
  const sun = new THREE.DirectionalLight(0xf4d3e5, 2.15);
  sun.position.set(-4, 8, 6); sun.castShadow = true;
  sun.shadow.mapSize.set(1024, 1024);
  Object.assign(sun.shadow.camera, { left: -5, right: 5, top: 5, bottom: -5 });
  scene.add(sun);
  const cool = new THREE.DirectionalLight(0x47dce8, 0.9); cool.position.set(4, 3, -5); scene.add(cool);
  const controls = new OrbitControls(camera, ui.canvas);
  controls.enableDamping = true; controls.dampingFactor = 0.075; controls.enablePan = false;
  controls.minZoom = 0.78; controls.maxZoom = 2.2;
  controls.minPolarAngle = 0.4; controls.maxPolarAngle = 1.35;
  controls.target.set(0, 1.0, 0);

  const ground = new THREE.Group(); scene.add(ground);
  const hex = (r, h, parent, mat, y) => {
    const m = mesh(parent, new THREE.CylinderGeometry(r, r, h, 8, 1), mat, 0, y, 0);
    m.rotation.y = Math.PI / 8; return m;
  };
  hex(2.7, 0.55, ground, material(colors.groundSide), -0.25);
  hex(2.69, 0.11, ground, material(colors.ground), 0.06);
  hex(2.18, 0.42, ground, material(colors.deckDark), 0.36);
  hex(2.12, 0.12, ground, material(colors.deck), 0.61);
  hex(1.86, 0.055, ground, material(colors.deckTop), 0.695);

  const core = new THREE.Group(); core.position.y = 0.73; core.scale.y = 0.76; scene.add(core);
  core.userData.part = 'core';
  hex(0.92, 0.22, core, material(colors.deckDark), 0.12);
  hex(0.76, 0.18, core, material(colors.coilDark), 0.31);
  mesh(core, new THREE.CylinderGeometry(0.36, 0.53, 1.23, 10), material(colors.coil), 0, 1.06, 0);
  mesh(core, new THREE.CylinderGeometry(0.34, 0.36, 0.15, 10), material(colors.coilLight), 0, 1.71, 0);
  mesh(core, new THREE.CylinderGeometry(0.23, 0.28, 0.31, 8), material(colors.coilDark), 0, 1.89, 0);
  const rotor = new THREE.Group(); rotor.position.y = 1.58; core.add(rotor);
  mesh(rotor, new THREE.TorusGeometry(0.49, 0.055, 6, 16), material(colors.copper), 0, 0, 0).rotation.x = Math.PI / 2;
  mesh(core, new THREE.TorusGeometry(0.46, 0.045, 6, 16), material(colors.oliveDark), 0, 0.94, 0).rotation.x = Math.PI / 2;
  for (let i = 0; i < 3; i++) {
    const a = i * Math.PI * 2 / 3;
    const x = Math.cos(a) * 0.22, z = Math.sin(a) * 0.22;
    mesh(core, new THREE.CylinderGeometry(0.045, 0.05, 0.42, 6), material(colors.coilLight), x, 2.22, z);
    mesh(core, new THREE.SphereGeometry(0.075, 6, 4), material(colors.cyan, 0.6), x, 2.46, z);
  }

  const terminals = new Map();
  const pulses = [];
  const positions = [
    ['north', -1.45, -0.8], ['hospital', 1.42, -0.72], ['south', 0.15, 1.48],
  ];
  const supports = [
    [-1.35, -1.32], [1.35, -1.32], [-1.36, 1.30], [1.36, 1.30],
  ];
  for (let i = 0; i < supports.length; i++) {
    const [x, z] = supports[i];
    const g = new THREE.Group(); g.position.set(x, 0.73, z); scene.add(g);
    const base = mesh(g, new THREE.BoxGeometry(0.42, 0.38, 0.48), material(colors.oliveDark), 0, 0.18, 0);
    base.rotation.y = Math.atan2(x, z) * 0.5;
    const cap = mesh(g, new THREE.BoxGeometry(0.45, 0.12, 0.5), material(colors.olive), 0, 0.43, 0);
    cap.rotation.y = base.rotation.y;
    const curve = makeTube(scene, [[x, 1.17, z], [x * 1.05, 1.82, z * 1.02], [x * 0.58, 2.03, z * 0.58], [x * 0.31, 1.85, z * 0.31]], 0.052,
      material(i % 2 ? colors.olive : colors.copper));
    const spark = mesh(scene, new THREE.SphereGeometry(0.063, 7, 5), material(colors.cyan, 2));
    pulses.push({ spark, curve, phase: i / supports.length });
  }
  for (const [id, x, z] of positions) {
    const g = new THREE.Group(); g.userData.part = id; g.position.set(x, 0.72, z); scene.add(g);
    const baseMat = material(colors.coilDark);
    mesh(g, new THREE.CylinderGeometry(0.19, 0.25, 0.2, 8), material(colors.deckDark), 0, 0.08, 0);
    mesh(g, new THREE.CylinderGeometry(0.13, 0.17, 0.58, 8), baseMat, 0, 0.45, 0);
    mesh(g, new THREE.CylinderGeometry(0.14, 0.14, 0.07, 8), material(colors.coilLight), 0, 0.76, 0);
    const led = mesh(g, new THREE.SphereGeometry(0.08, 7, 5), material(colors.cyan, 1.4), 0, 0.86, 0);
    terminals.set(id, { group: g, led, baseMat });
    makeTube(scene, [[x, 1.48, z], [x * 0.8, 1.77, z * 0.8], [x * 0.4, 1.76, z * 0.4]], 0.036, material(colors.coilLight));
  }
  for (let i = 0; i < 8; i++) {
    const a = i * Math.PI / 4;
    const x = Math.cos(a) * 1.78, z = Math.sin(a) * 1.78;
    mesh(scene, new THREE.BoxGeometry(0.13, 0.075, 0.22), material(colors.deckDark), x, 0.74, z).rotation.y = a;
  }
  const energyRing = mesh(scene, new THREE.TorusGeometry(1.76, 0.022, 5, 8), material(colors.cyan, 0.3), 0, 0.75, 0);
  energyRing.rotation.x = Math.PI / 2;

  const ray = new THREE.Raycaster(), mouse = new THREE.Vector2();
  function pick(e) {
    const b = ui.canvas.getBoundingClientRect();
    mouse.set((e.clientX - b.left) / b.width * 2 - 1, -(e.clientY - b.top) / b.height * 2 + 1);
    ray.setFromCamera(mouse, camera);
    for (const hit of ray.intersectObjects([core, ...[...terminals.values()].map((v) => v.group)], true)) {
      for (let obj = hit.object; obj; obj = obj.parent) if (obj.userData.part) return obj.userData.part;
    }
    return null;
  }
  ui.canvas.addEventListener('pointermove', (e) => {
    const part = pick(e); ui.canvas.classList.toggle('is-pointing', !!part);
  });
  ui.canvas.addEventListener('click', (e) => { const part = pick(e); if (part) select(part); });
  ui.canvas.addEventListener('pointerdown', () => ui.canvas.classList.add('is-dragging'));
  window.addEventListener('pointerup', () => ui.canvas.classList.remove('is-dragging'));
  const initial = camera.position.clone();
  function reset() { camera.position.copy(initial); controls.target.set(0, 1.0, 0); controls.update(); }
  function resize() {
    const w = ui.canvas.clientWidth, h = ui.canvas.clientHeight;
    const aspect = w / h;
    const halfWidth = Math.max(3.15, 3.8 * aspect);
    camera.left = -halfWidth; camera.right = halfWidth;
    camera.top = halfWidth / aspect; camera.bottom = -halfWidth / aspect;
    camera.updateProjectionMatrix(); renderer.setSize(w, h, false);
  }
  new ResizeObserver(resize).observe(ui.canvas); resize();
  const clock = new THREE.Clock();
  let generation = 1, lastGeneration = 1;
  function frame() {
    requestAnimationFrame(frame); controls.update();
    const t = clock.elapsedTime;
    rotor.rotation.y = t * 0.38;
    energyRing.material.emissiveIntensity = 0.35 + 0.3 * Math.sin(t * 2.1);
    for (const { spark, curve, phase } of pulses) spark.position.copy(curve.getPoint((t * 0.23 + phase) % 1));
    for (const [id, terminal] of terminals) {
      const f = state.feeders.find((x) => x.id === id);
      const ratio = f ? f.load_kw / f.capacity_kw : 0;
      terminal.led.material.emissiveIntensity = 0.5 + ratio * 1.7 + 0.22 * Math.sin(t * 2.4 + ratio * 5);
      terminal.baseMat.emissiveIntensity = state.selected === id ? 0.38 : 0;
    }
    energyRing.material.color.setHex(generation >= 2 ? colors.plum : colors.cyan);
    core.children[0].material.emissiveIntensity = state.selected === 'core' ? 0.3 : 0;
    if (generation !== lastGeneration) { energyRing.scale.setScalar(1 + 0.14 * Math.sin(t * 7)); lastGeneration = generation; }
    renderer.render(scene, camera);
  }
  frame();
  return { reset, generation: (g) => { generation = g; } };
}

let model = null;
try { model = createModel(); }
catch (error) { ui.fallback.hidden = false; ui.canvas.hidden = true; }
ui.reset.addEventListener('click', () => model?.reset());
ui.toggle.addEventListener('click', () => {
  const open = ui.toggle.getAttribute('aria-expanded') !== 'true';
  ui.toggle.setAttribute('aria-expanded', String(open));
  $('status-panel').classList.toggle('is-expanded', open);
});
window.addEventListener('keydown', (e) => { if (e.key.toLowerCase() === 'r') model?.reset(); });
for (let i = 0; i < 21; i++) ui.genTrack.append(document.createElement('span'));

function addRow(parent, label, value, note = '') {
  const wrap = document.createElement('div'); wrap.className = 'row';
  const dt = document.createElement('dt'); dt.className = 'label'; dt.textContent = label;
  const dd = document.createElement('dd'); dd.textContent = `${value}${note ? ` ${note}` : ''}`;
  wrap.append(dt, dd); parent.append(wrap);
}
function select(part) { state.selected = part; renderInspector(); $('hint').classList.add('is-used'); }
function renderInspector() {
  const panel = ui.inspector; panel.replaceChildren();
  const head = document.createElement('div'); head.className = 'insp__head';
  const title = document.createElement('span'); title.className = 'label';
  title.textContent = state.selected ? 'Installation component' : 'Inside this service';
  const count = document.createElement('span'); count.className = 'label';
  count.textContent = '3 feeder circuits'; head.append(title, count); panel.append(head);
  if (state.selected) {
    const back = document.createElement('button'); back.className = 'back'; back.textContent = '← All components';
    back.addEventListener('click', () => select(null)); panel.append(back);
    const label = document.createElement('h2'); label.className = 'insp__title';
    label.textContent = state.selected === 'core' ? 'Generator core' : `${state.selected} feeder`;
    panel.append(label);
    const list = document.createElement('dl'); list.className = 'rows'; panel.append(list);
    if (state.selected === 'core') {
      addRow(list, 'Function', 'Grid dispatch');
      addRow(list, 'Firmware', state.status?.firmware ?? '—');
      addRow(list, 'Generation', state.status?.generation ?? '—', 'of 21');
      addRow(list, 'Protected records', state.status?.records ?? '—');
      addRow(list, 'Power circuits', state.feeders.length);
    } else {
      const f = state.feeders.find((x) => x.id === state.selected);
      if (f) {
        addRow(list, 'Load', `${f.load_kw} / ${f.capacity_kw}`, 'kW');
        addRow(list, 'Voltage', f.voltage_v, 'V');
        addRow(list, 'Solar', f.solar_kw, 'kW');
        addRow(list, 'Battery', f.battery_kwh, 'kWh');
        addRow(list, 'Available headroom', f.capacity_kw - f.load_kw, 'kW');
      }
    }
  } else {
    const list = document.createElement('div'); list.className = 'items'; panel.append(list);
    for (const [id, name] of [['core', 'Generator core'], ...state.feeders.map((f) => [f.id, `${f.id} feeder`])]) {
      const button = document.createElement('button'); button.className = 'item tone-ok';
      const dot = document.createElement('span'); dot.className = 'item__dot';
      const label = document.createElement('span'); label.className = 'item__name'; label.textContent = name;
      const value = document.createElement('span'); value.className = 'item__val';
      const f = state.feeders.find((x) => x.id === id);
      value.textContent = f ? `${f.load_kw}/${f.capacity_kw} kW` : `Gen ${state.status?.generation ?? '—'}`;
      button.append(dot, label, value);
      if (f) {
        const track = document.createElement('span'); track.className = 'meter';
        const fill = document.createElement('span'); fill.className = 'meter__fill';
        fill.style.width = `${clamp(f.load_kw / f.capacity_kw * 100, 0, 100)}%`;
        track.append(fill); button.append(track);
      }
      button.addEventListener('click', () => select(id)); list.append(button);
    }
  }
}
function showGeneration(from, status) {
  text(ui.bannerFrom, String(from).padStart(2, '0'));
  text(ui.bannerTo, String(status.generation).padStart(2, '0'));
  text(ui.bannerName, status.firmware);
  ui.banner.hidden = false; setTimeout(() => { ui.banner.hidden = true; }, 3600);
}
async function poll() {
  try {
    const [a, b] = await Promise.all([
      fetch('/api/v1/status', { cache: 'no-store' }),
      fetch('/api/v1/feeders', { cache: 'no-store' }),
    ]);
    if (!a.ok || !b.ok) throw Error('telemetry unavailable');
    const status = await a.json(), network = await b.json();
    if (!Number.isInteger(status.generation) || !Array.isArray(network.feeders)) throw Error('invalid telemetry');
    const prev = state.status?.generation;
    state.status = status; state.feeders = network.feeders;
    state.online = true; ui.app.dataset.link = 'live';
    text(ui.service, status.service); text(ui.team, status.team);
    text(ui.link, 'Live'); text(ui.gen, String(status.generation).padStart(2, '0'));
    text(ui.round, status.round); text(ui.records, status.records);
    text(ui.firmware, status.firmware); text(ui.window, `Rounds ${status.generation_start_round}–${status.generation_start_round + 9}`);
    text(ui.sha, status.sha256); text(ui.note, 'One service · three internal feeder circuits');
    const load = state.feeders.reduce((sum, f) => sum + f.load_kw, 0);
    const capacity = state.feeders.reduce((sum, f) => sum + f.capacity_kw, 0);
    text(ui.load, `${load}/${capacity} kW`);
    ui.windowBar.style.width = `${clamp(((status.round ?? status.generation_start_round) - status.generation_start_round + 1) * 10, 0, 100)}%`;
    [...ui.genTrack.children].forEach((tick, i) => tick.classList.toggle('is-lit', i < status.generation));
    model?.generation(status.generation);
    if (prev != null && prev !== status.generation) showGeneration(prev, status);
    document.title = `${status.team} · City Grid`;
    renderInspector();
  } catch (error) {
    state.online = false; ui.app.dataset.link = 'offline';
    text(ui.link, 'Offline'); text(ui.note, 'Telemetry unavailable. The installation view remains available.');
  }
}
renderInspector(); poll(); setInterval(poll, 4000);
