// The map page. It draws the map on a canvas and asks the server for tiles and routes.

type Point = { x: number; y: number }; // Position on the world map, both from 0 to 1 (Web Mercator)
type Place = { name: string; rank: number; population: number; lat: number; lon: number };
type Info = { box: [number, number, number, number]; date: string; places: Place[] };
type Answer = { meters: number; seconds: number; fromRoad: number; toRoad: number; points: [number, number][] };
type Tile = { state: "loading" | "ready" | "failed"; paths: Map<number, Path2D> };

const TILE_PIXELS = 256;
const TILE_UNITS = 4096;
const MAX_TILE_ZOOM = 14;
const MAX_ZOOM = 19;
const RIVER = 100;
const LAKE = 101;

// Road classes from the server, the most important first: width at zoom 14, color, border
const ROADS: [number, string, string][] = [
  [5.2, "#e2925f", "#b9673a"], // Motorway
  [4.6, "#ecaf74", "#c08345"], // Trunk
  [4.2, "#f3cf8e", "#c4a05c"], // Primary
  [2.8, "#ecaf74", "#c08345"], // Ramp
  [3.6, "#f8e6b4", "#c9b684"], // Secondary
  [3.0, "#ffffff", "#bdb8ab"], // Tertiary
  [2.1, "#ffffff", "#c9c5ba"], // Minor
  [1.1, "#ffffff", "#d3cfc5"], // Service
];
const BACKGROUND = "#f3f1eb";
const WATER = "#a9cbe0";
const ROUTE = "#1a56c4";
const PLACE_ZOOMS = [6, 8.5, 11.5, 12.5, 13.5]; // From which zoom a city, town, village ... has a name

function element<T extends HTMLElement>(id: string): T {
  return document.getElementById(id) as T;
}

const canvas = element<HTMLCanvasElement>("map");
const context = canvas.getContext("2d")!;
const statusText = element("status");
const result = element("result");
const clearButton = element("clear");

const view = { x: 0.5, y: 0.5, zoom: 8 }; // The middle of the screen
let minZoom = 5;
let places: (Place & Point)[] = [];
let chosen: Point[] = []; // Start and destination
let route: Point[] = [];

// --- Coordinates ---

function project(lat: number, lon: number): Point {
  const sin = Math.sin((lat * Math.PI) / 180);
  return { x: (lon + 180) / 360, y: 0.5 - Math.atanh(sin) / (2 * Math.PI) };
}

function toDegrees({ x, y }: Point): string {
  const lat = (Math.atan(Math.sinh((0.5 - y) * 2 * Math.PI)) * 180) / Math.PI;
  return `${lat.toFixed(7)},${(x * 360 - 180).toFixed(7)}`;
}

const worldPixels = () => TILE_PIXELS * 2 ** view.zoom;

function toScreen(p: Point): Point {
  const size = worldPixels();
  return { x: (p.x - view.x) * size + canvas.clientWidth / 2, y: (p.y - view.y) * size + canvas.clientHeight / 2 };
}

function toWorld(screen: Point): Point {
  const size = worldPixels();
  return { x: view.x + (screen.x - canvas.clientWidth / 2) / size, y: view.y + (screen.y - canvas.clientHeight / 2) / size };
}

// --- Tiles ---

const tiles = new Map<string, Tile>();
const MAX_TILES = 400;

function tileAt(zoom: number, x: number, y: number): Tile {
  const key = `z=${zoom}&x=${x}&y=${y}`;
  let tile = tiles.get(key);
  if (tile) {
    tiles.delete(key); // Moves the tile to the end, so that the oldest ones are at the beginning
  } else {
    tile = { state: "loading", paths: new Map() };
    void loadTile(key, tile);
  }
  tiles.set(key, tile);
  return tile;
}

async function loadTile(key: string, tile: Tile) {
  try {
    const response = await fetch(`api/tile?${key}`);
    if (!response.ok) throw new Error(response.statusText);
    const data = new DataView(await response.arrayBuffer());
    for (let i = 0; i < data.byteLength; ) {
      const kind = data.getInt32(i, true);
      const count = data.getInt32(i + 4, true);
      let path = tile.paths.get(kind);
      if (!path) tile.paths.set(kind, (path = new Path2D()));
      i += 8;
      for (let k = 0; k < count; k++, i += 8) {
        const x = data.getInt32(i, true);
        const y = data.getInt32(i + 4, true);
        if (k === 0) path.moveTo(x, y);
        else path.lineTo(x, y);
      }
    }
    tile.state = "ready";
  } catch {
    tile.state = "failed";
    setTimeout(() => {
      tiles.delete(key); // Try again the next time the tile is visible
      redraw();
    }, 3000);
  }
  redraw();
}

/** The tiles on the screen. As long as a tile is missing, a bigger one that is already there stands in. */
function visibleTiles(): { tile: Tile; zoom: number; x: number; y: number }[] {
  const zoom = Math.max(0, Math.min(MAX_TILE_ZOOM, Math.round(view.zoom)));
  const count = 2 ** zoom;
  const topLeft = toWorld({ x: 0, y: 0 });
  const bottomRight = toWorld({ x: canvas.clientWidth, y: canvas.clientHeight });
  const limit = (v: number) => Math.max(0, Math.min(count - 1, Math.floor(v * count)));
  const found = new Map<Tile, { tile: Tile; zoom: number; x: number; y: number }>();
  for (let y = limit(topLeft.y); y <= limit(bottomRight.y); y++) {
    for (let x = limit(topLeft.x); x <= limit(bottomRight.x); x++) {
      const tile = tileAt(zoom, x, y);
      if (tile.state === "ready") {
        found.set(tile, { tile, zoom, x, y });
        continue;
      }
      for (let up = 1; up <= zoom; up++) {
        const parent = tiles.get(`z=${zoom - up}&x=${x >> up}&y=${y >> up}`);
        if (parent?.state === "ready") {
          found.set(parent, { tile: parent, zoom: zoom - up, x: x >> up, y: y >> up });
          break;
        }
      }
    }
  }
  for (const key of tiles.keys()) {
    if (tiles.size <= MAX_TILES) break;
    tiles.delete(key);
  }
  return [...found.values()].sort((a, b) => a.zoom - b.zoom);
}

// --- Drawing ---

let isWaiting = false;

function redraw() {
  if (isWaiting) return;
  isWaiting = true;
  requestAnimationFrame(() => {
    isWaiting = false;
    draw();
  });
}

// The roads and the water are drawn into a picture of their own. While the map moves, only this picture
// is moved, because drawing thousands of roads again for every frame would be slow.
const picture = document.createElement("canvas");
const pictureContext = picture.getContext("2d")!;
let pictureView = { ...view, time: -Infinity };
let movedAt = -Infinity;
const REST = 120; // Milliseconds without a movement until the map is sharp again
const OLDEST = 500; // Age of the picture when it is made again during a long movement

function draw() {
  const ratio = window.devicePixelRatio || 1;
  const width = Math.round(canvas.clientWidth * ratio);
  const height = Math.round(canvas.clientHeight * ratio);
  const now = performance.now();
  const isNewSize = canvas.width !== width || canvas.height !== height;
  if (isNewSize) {
    canvas.width = picture.width = width;
    canvas.height = picture.height = height;
  }
  if (isNewSize || now - movedAt >= REST || now - pictureView.time > OLDEST) {
    drawPicture(ratio);
    pictureView = { ...view, time: performance.now() };
  }

  context.setTransform(ratio, 0, 0, ratio, 0, 0);
  context.fillStyle = BACKGROUND;
  context.fillRect(0, 0, canvas.clientWidth, canvas.clientHeight);
  const scale = 2 ** (view.zoom - pictureView.zoom);
  const middle = toScreen(pictureView);
  const [w, h] = [canvas.clientWidth * scale, canvas.clientHeight * scale];
  context.drawImage(picture, middle.x - w / 2, middle.y - h / 2, w, h);

  drawRoute();
  drawPlaces(canvas.clientWidth, canvas.clientHeight);
  chosen.forEach((p, i) => drawMarker(toScreen(p), i === 0 ? "A" : "B"));
  if (canvas.matches(":focus-visible")) drawCross(canvas.clientWidth / 2, canvas.clientHeight / 2);
}

let restTimer = 0;

function moved() {
  movedAt = performance.now();
  clearTimeout(restTimer);
  restTimer = setTimeout(redraw, REST + 10);
  redraw();
}

function drawPicture(ratio: number) {
  const context = pictureContext;
  context.setTransform(1, 0, 0, 1, 0, 0);
  context.fillStyle = BACKGROUND;
  context.fillRect(0, 0, picture.width, picture.height);

  const shown = visibleTiles();
  const forTiles = (kind: number, use: (path: Path2D, scale: number) => void) => {
    for (const { tile, zoom, x, y } of shown) {
      const path = tile.paths.get(kind);
      if (!path) continue;
      const corner = toScreen({ x: x / 2 ** zoom, y: y / 2 ** zoom });
      const scale = (TILE_PIXELS * 2 ** (view.zoom - zoom)) / TILE_UNITS;
      context.setTransform(ratio * scale, 0, 0, ratio * scale, ratio * corner.x, ratio * corner.y);
      use(path, scale);
    }
  };
  const stroke = (kind: number, color: string, pixels: number) => {
    context.strokeStyle = color;
    context.lineCap = pixels > 3 ? "round" : "butt"; // Nobody sees the corners of thin lines, but they are slow
    context.lineJoin = pixels > 3 ? "round" : "bevel";
    forTiles(kind, (path, scale) => {
      context.lineWidth = pixels / scale;
      context.stroke(path);
    });
  };

  const growth = 2 ** ((view.zoom - 14) * 0.62);
  context.fillStyle = WATER;
  forTiles(LAKE, (path) => context.fill(path, "evenodd"));
  stroke(RIVER, WATER, Math.max(1.2, 7 * growth));
  const widths = ROADS.map(([base]) => Math.max(0.8, base * growth));
  for (let kind = ROADS.length - 1; kind >= 0; kind--) {
    if (widths[kind]! > 1.6) stroke(kind, ROADS[kind]![2], widths[kind]! + 1.6);
  }
  for (let kind = ROADS.length - 1; kind >= 0; kind--) {
    // Thin lines have no border, so they need the darker color
    stroke(kind, ROADS[kind]![widths[kind]! > 1.6 ? 1 : 2], widths[kind]!);
  }
}

function drawRoute() {
  if (route.length === 0) return;
  context.lineCap = context.lineJoin = "round";
  const line = (points: Point[]) => {
    context.beginPath();
    for (const p of points.map(toScreen)) context.lineTo(p.x, p.y);
  };
  line(route);
  context.strokeStyle = "#ffffff";
  context.lineWidth = 9;
  context.stroke();
  context.strokeStyle = ROUTE;
  context.lineWidth = 5.5;
  context.stroke();

  // Dots from the clicked points to the road
  context.setLineDash([1, 7]);
  context.lineWidth = 3;
  for (const [a, b] of [[chosen[0], route[0]], [chosen[1], route[route.length - 1]]]) {
    if (!a || !b) continue;
    line([a, b]);
    context.stroke();
  }
  context.setLineDash([]);
}

function drawPlaces(width: number, height: number) {
  const used: [number, number, number, number][] = [];
  context.textAlign = "center";
  context.textBaseline = "middle";
  context.lineJoin = "round";
  for (const place of places) {
    if (view.zoom < PLACE_ZOOMS[place.rank]!) continue;
    const { x, y } = toScreen(place);
    if (x < -100 || y < -20 || x > width + 100 || y > height + 20) continue;
    const size = [17, 14.5, 13, 12.5, 12][place.rank]!;
    context.font = `${place.rank < 2 ? 600 : 500} ${size}px system-ui, sans-serif`;
    const half = context.measureText(place.name).width / 2 + 6;
    const box: [number, number, number, number] = [x - half, y - size, x + half, y + size];
    if (used.some((b) => box[0] < b[2] && box[2] > b[0] && box[1] < b[3] && box[3] > b[1])) continue;
    used.push(box);
    context.strokeStyle = "rgb(255 255 255 / 85%)";
    context.lineWidth = 4;
    context.strokeText(place.name, x, y);
    context.fillStyle = place.rank < 2 ? "#1d2433" : "#4a5263";
    context.fillText(place.name, x, y);
  }
}

function drawMarker({ x, y }: Point, letter: string) {
  context.beginPath();
  context.arc(x, y, 13, 0, 2 * Math.PI);
  context.fillStyle = letter === "A" ? "#ffffff" : ROUTE;
  context.fill();
  context.strokeStyle = letter === "A" ? ROUTE : "#ffffff";
  context.lineWidth = 3;
  context.stroke();
  context.fillStyle = context.strokeStyle;
  context.font = "700 14px system-ui, sans-serif";
  context.textAlign = "center";
  context.textBaseline = "middle";
  context.fillText(letter, x, y + 1);
}

function drawCross(x: number, y: number) {
  context.beginPath();
  context.moveTo(x - 10, y);
  context.lineTo(x + 10, y);
  context.moveTo(x, y - 10);
  context.lineTo(x, y + 10);
  context.strokeStyle = "#1d2433";
  context.lineWidth = 2;
  context.stroke();
}

// --- Moving the map ---

function moveBy(dx: number, dy: number) {
  view.x = Math.max(0, Math.min(1, view.x - dx / worldPixels()));
  view.y = Math.max(0, Math.min(1, view.y - dy / worldPixels()));
  moved();
}

/** Zooms in or out, while the place under the given position stays where it is. */
function zoomBy(steps: number, around: Point = { x: canvas.clientWidth / 2, y: canvas.clientHeight / 2 }) {
  const before = toWorld(around);
  view.zoom = Math.max(minZoom, Math.min(MAX_ZOOM, view.zoom + steps));
  const after = toWorld(around);
  view.x += before.x - after.x;
  view.y += before.y - after.y;
  moved();
}

function showBox([west, south, east, north]: Info["box"]) {
  const a = project(north, west);
  const b = project(south, east);
  const fit = Math.min(canvas.clientWidth / (b.x - a.x), canvas.clientHeight / (b.y - a.y)) / TILE_PIXELS;
  view.x = (a.x + b.x) / 2;
  view.y = (a.y + b.y) / 2;
  view.zoom = Math.max(3, Math.min(MAX_ZOOM - 2, Math.log2(fit)));
  minZoom = Math.max(2, view.zoom - 1.5);
}

const fingers = new Map<number, Point>();
let isClick = false;
let pressed: Point = { x: 0, y: 0 };

canvas.addEventListener("pointerdown", (event) => {
  if (event.button !== 0) return;
  canvas.setPointerCapture(event.pointerId);
  fingers.set(event.pointerId, { x: event.offsetX, y: event.offsetY });
  isClick = fingers.size === 1;
  pressed = { x: event.offsetX, y: event.offsetY };
});

canvas.addEventListener("pointermove", (event) => {
  const old = fingers.get(event.pointerId);
  if (!old) return;
  const now = { x: event.offsetX, y: event.offsetY };
  if (isClick && Math.hypot(now.x - pressed.x, now.y - pressed.y) < 6) return;
  if (isClick) canvas.classList.add("moving");
  isClick = false;
  const other = [...fingers].find(([id]) => id !== event.pointerId)?.[1];
  fingers.set(event.pointerId, now);
  if (!other) {
    moveBy(now.x - old.x, now.y - old.y);
    return;
  }
  moveBy((now.x - old.x) / 2, (now.y - old.y) / 2);
  const distance = (p: Point) => Math.max(1, Math.hypot(p.x - other.x, p.y - other.y));
  zoomBy(Math.log2(distance(now) / distance(old)), { x: (now.x + other.x) / 2, y: (now.y + other.y) / 2 });
});

function release(event: PointerEvent) {
  if (!fingers.delete(event.pointerId)) return;
  canvas.classList.remove("moving");
  if (isClick && event.type === "pointerup") choose(toWorld({ x: event.offsetX, y: event.offsetY }));
  isClick = false;
}
canvas.addEventListener("pointerup", release);
canvas.addEventListener("pointercancel", release);

canvas.addEventListener(
  "wheel",
  (event) => {
    event.preventDefault();
    const pixels = event.deltaMode === WheelEvent.DOM_DELTA_LINE ? event.deltaY * 33 : event.deltaY;
    const steps = Math.max(-1, Math.min(1, -pixels * (event.ctrlKey ? 0.01 : 0.004)));
    zoomBy(steps, { x: event.offsetX, y: event.offsetY });
  },
  { passive: false },
);

canvas.addEventListener("keydown", (event) => {
  const actions: Record<string, () => void> = {
    ArrowLeft: () => moveBy(80, 0),
    ArrowRight: () => moveBy(-80, 0),
    ArrowUp: () => moveBy(0, 80),
    ArrowDown: () => moveBy(0, -80),
    "+": () => zoomBy(0.5),
    "-": () => zoomBy(-0.5),
    Enter: () => choose({ x: view.x, y: view.y }),
  };
  const action = actions[event.key];
  if (!action || event.ctrlKey || event.metaKey || event.altKey) return;
  event.preventDefault();
  action();
});
canvas.addEventListener("focus", redraw);
canvas.addEventListener("blur", redraw);
element("zoom-in").addEventListener("click", () => zoomBy(1));
element("zoom-out").addEventListener("click", () => zoomBy(-1));
new ResizeObserver(redraw).observe(canvas);

// --- Route ---

let request = 0; // Only the answer to the newest question counts

function choose(point: Point) {
  if (chosen.length === 2) reset();
  chosen.push(point);
  clearButton.hidden = false;
  if (chosen.length === 1) {
    statusText.textContent = "Now click the destination.";
    redraw();
  } else {
    void findRoute(chosen[0]!, chosen[1]!);
  }
}

function reset() {
  request++;
  chosen = [];
  route = [];
  result.hidden = clearButton.hidden = true;
  statusText.textContent = "Click the start on the map.";
  redraw();
}

async function findRoute(from: Point, to: Point) {
  const mine = ++request;
  statusText.textContent = "Searching …";
  redraw();
  let message = "";
  let answer: Answer | undefined;
  try {
    const response = await fetch(`api/route?from=${toDegrees(from)}&to=${toDegrees(to)}`);
    const body: Answer & { error?: string } = await response.json();
    if (response.ok) answer = body;
    else message = body.error ?? "The route could not be found.";
  } catch {
    message = "The server does not answer. Is it still running?";
  }
  if (mine !== request) return;
  if (answer) {
    route = answer.points.map(([lat, lon]) => project(lat, lon));
    element("time").textContent = formatTime(answer.seconds);
    element("distance").textContent = formatDistance(answer.meters);
    message = "Fastest way by car, without traffic.";
    if (answer.fromRoad >= 100) message += ` The route starts ${formatDistance(answer.fromRoad)} from your point.`;
    if (answer.toRoad >= 100) message += ` The route ends ${formatDistance(answer.toRoad)} from your point.`;
  }
  result.hidden = !answer;
  statusText.textContent = message;
  redraw();
}

function formatTime(seconds: number): string {
  const minutes = Math.round(seconds / 60);
  if (minutes < 1) return "< 1 min";
  return minutes < 60 ? `${minutes} min` : `${Math.floor(minutes / 60)} h ${minutes % 60} min`;
}

function formatDistance(meters: number): string {
  if (meters < 995) return `${Math.round(meters / 10) * 10} m`;
  return `${(meters / 1000).toFixed(meters < 99_950 ? 1 : 0)} km`;
}

clearButton.addEventListener("click", () => {
  reset();
  canvas.focus({ preventScroll: true });
});

// --- Start ---

try {
  const response = await fetch("api/info");
  if (!response.ok) throw new Error(response.statusText);
  const info: Info = await response.json();
  places = info.places
    .map((place) => ({ ...place, ...project(place.lat, place.lon) }))
    .sort((a, b) => a.rank - b.rank || b.population - a.population);
  if (info.date) element("date").textContent = `Map data from ${info.date}`;
  showBox(info.box);
  reset();
} catch {
  statusText.textContent = "The map could not be loaded. Is the server still running?";
}
