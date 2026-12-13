// reprise web app. DOM is built with textContent and element APIs only: the CSP enforces Trusted
// Types, so any innerHTML would throw.

type Status = "new" | "drafted" | "sent" | "skipped";
interface Row {
  id: number;
  first_name: string;
  last_name: string;
  email: string;
  also_to: string;
  cc: string;
  title: string;
  company: string;
  linkedin_url: string;
  connected_on: string;
  notes: string;
  context: string;
  events: string[];
  campaign: string;
  channel: string;
  draft: string;
  status: Status;
  last_contacted: string;
  send_url: string;
  created?: boolean;
}
interface Page {
  total: number;
  items: Row[];
}
interface Campaign {
  name: string;
  brief: string;
  event: string;
  since: string;
  channel: string;
}
interface EventCount {
  name: string;
  count: number;
}
interface Preset {
  name: string;
  label: string;
  command: string;
}
interface Settings {
  agent: string;
  samples: string;
  instructions: string;
  gmail_account: string;
  presets: Preset[];
  detected: string;
}
interface ImportResult {
  added: number;
  merged: number;
  skipped: number;
}
interface Change {
  id: number;
  field: string;
  old: string;
  at: string;
}
type Draftable = Pick<Row, "events"> & Partial<Row>;
type View = "queue" | "contacts" | "campaigns" | "settings";
type Layout = "list" | "cards";

// --- DOM helpers -------------------------------------------------------------

function $<T extends Element = HTMLElement>(selector: string, root: ParentNode = document): T {
  const found = root.querySelector<T>(selector);
  if (!found) throw new Error(`missing element ${selector}`);
  return found;
}

function el<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  props: Partial<HTMLElementTagNameMap[K]> = {},
  ...children: (Node | string)[]
): HTMLElementTagNameMap[K] {
  const node = Object.assign(document.createElement(tag), props);
  node.append(...children);
  return node;
}

/** A button that stays disabled while its action runs, so a double click can't run it twice. */
function button(text: string, onClick: () => unknown, className = ""): HTMLButtonElement {
  const b = el("button", { type: "button", textContent: text, className });
  b.addEventListener("click", () => {
    b.disabled = true;
    Promise.resolve(onClick())
      .catch((err: unknown) => {
        say("#progress", errorText(err));
      })
      .finally(() => {
        b.disabled = false;
      });
  });
  return b;
}

function say(selector: string, text: string): void {
  const node = document.querySelector(selector);
  if (node) node.textContent = text;
}

const input = (selector: string, root?: ParentNode): HTMLInputElement => $<HTMLInputElement>(selector, root);
const select = (selector: string, root?: ParentNode): HTMLSelectElement => $<HTMLSelectElement>(selector, root);
const textarea = (selector: string, root?: ParentNode): HTMLTextAreaElement => $<HTMLTextAreaElement>(selector, root);
const fullName = (c: Partial<Row>): string =>
  `${c.first_name ?? ""} ${c.last_name ?? ""}`.trim() || (c.email ?? "") || "Unnamed";
const initials = (c: Partial<Row>): string =>
  fullName(c)
    .split(/\s+/)
    .slice(0, 2)
    .map((w) => w.charAt(0).toUpperCase())
    .join("");
const errorText = (err: unknown): string => (err instanceof Error ? err.message : String(err));

/** Form fields as strings (file inputs are skipped). */
function formValues(form: HTMLFormElement): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, value] of new FormData(form)) {
    if (typeof value === "string") out[key] = value;
  }
  return out;
}

function fillForm(form: HTMLFormElement, values: object): void {
  for (const field of form.elements) {
    if (
      field instanceof HTMLInputElement ||
      field instanceof HTMLTextAreaElement ||
      field instanceof HTMLSelectElement
    ) {
      if (field.type === "file" || !field.name) continue;
      const value: unknown = Reflect.get(values, field.name);
      field.value = typeof value === "string" ? value : "";
    }
  }
}

/** Display preferences live in this browser only; storage can be blocked, so failures are ignored. */
const prefs = {
  get(key: string): string {
    try {
      return localStorage.getItem(key) ?? "";
    } catch {
      return "";
    }
  },
  set(key: string, value: string): void {
    try {
      localStorage.setItem(key, value);
    } catch {
      // keep it for this visit only
    }
  },
};

// --- API ---------------------------------------------------------------------

const campaign = (): string => select("#campaign").value;

function errorMessage(data: unknown, fallback: string): string {
  if (typeof data === "object" && data !== null && "error" in data && typeof data.error === "string") return data.error;
  return fallback;
}

/** Calls our own API. Responses are trusted to match T: they come from the Go server in this binary. */
async function api<T>(path: string, body?: object, signal?: AbortSignal): Promise<T> {
  const init: RequestInit =
    body === undefined
      ? {}
      : {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ campaign: campaign(), ...body }),
        };
  if (signal) init.signal = signal;
  let res: Response;
  try {
    res = await fetch(path, init);
  } catch (err) {
    if (signal?.aborted) throw err;
    throw new Error("Can't reach reprise. Is `reprise serve` still running in your terminal?");
  }
  const data: unknown = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(errorMessage(data, `${String(res.status)} ${res.statusText}`));
  return data as T; // trusted same-origin API
}

const query = (params: Record<string, string | number>): string =>
  new URLSearchParams(Object.entries(params).map(([k, v]) => [k, String(v)])).toString();

// --- state -------------------------------------------------------------------

const state = {
  page: 1,
  total: 0,
  items: [] as Row[],
  campaigns: [] as Campaign[],
  events: [] as EventCount[],
  selected: new Set<number>(),
  current: null as Row | null,
  layout: (prefs.get("queue-layout") === "cards" ? "cards" : "list") as Layout,
};

/** The follow-up queue: people in the campaign still to write to. */
const queue = {
  items: [] as Row[],
  pick: null as number | null,
  writing: new Set<number>(),
  run: null as AbortController | null,
};

const pageSize = (): number => Number(select("#size").value);
const pageCount = (): number => Math.max(1, Math.ceil(state.total / pageSize()));
const currentCampaign = (): Campaign | undefined => state.campaigns.find((c) => c.name === campaign());
const channelFor = (c: Partial<Row>): string =>
  c.channel || currentCampaign()?.channel || (c.linkedin_url || !c.email ? "linkedin" : "email");

function audienceText(c: Campaign): string {
  const who = [c.event && `people from ${c.event}`, c.since && `connected since ${c.since}`].filter(Boolean).join(", ");
  return who ? who.charAt(0).toUpperCase() + who.slice(1) : "Everyone";
}

// --- views (#/queue, #/contacts, …) -------------------------------------------

const VIEWS: readonly View[] = ["queue", "contacts", "campaigns", "settings"];
const isView = (v: string): v is View => (VIEWS as readonly string[]).includes(v);

/** The address: #/view, or #/contacts/<id> for one person, so Back and Forward return to them. */
function route(): { view: View; id: number | null } {
  const [first = "", second = ""] = location.hash.replace(/^#\/?/, "").split("/");
  const home = prefs.get("home");
  const view = isView(first) ? first : isView(home) ? home : "queue";
  const id = Number(second);
  return { view, id: view === "contacts" && Number.isInteger(id) && id > 0 ? id : null };
}

const currentView = (): View => route().view;

/** Opens a contact as its own page in the history. */
function openPerson(id: number): void {
  const hash = `#/contacts/${String(id)}`;
  if (location.hash === hash) void openContact(id, true);
  else location.hash = hash;
}

/** Shows a view and puts focus on something in it, without the heading taking focus first. */
function showAndFocus(view: View, target: string): void {
  if (currentView() !== view) history.pushState(null, "", `#/${view}`);
  showView(false);
  $(target).focus();
}

const goTo = (view: View): void => {
  location.hash = `#/${view}`;
};

function showView(focus: boolean): void {
  const view = currentView();
  for (const v of VIEWS) $(`#${v}`).hidden = v !== view;
  for (const a of document.querySelectorAll<HTMLAnchorElement>(".views a")) {
    if (a.hash === `#/${view}`) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  }
  say("#progress", "");
  if (view === "settings") void loadSettings();
  if (focus) $(`#${view}-title`).focus();
}

function onRoute(focus: boolean): void {
  const { id } = route();
  showView(focus && id === null);
  if (id !== null) void openContact(id, focus);
}

function setupViews(): void {
  addEventListener("hashchange", () => {
    onRoute(true);
  });
  showView(false); // a contact in the address opens after the first load, once the campaign is known
  $("#back").addEventListener("click", () => {
    history.back();
  });
  $("#forward").addEventListener("click", () => {
    history.forward();
  });
}

// --- theme (two states: follow the system, or its opposite) -------------------

function setupTheme(): void {
  const scheme = $<HTMLMetaElement>('meta[name="color-scheme"]');
  const systemDark = matchMedia("(prefers-color-scheme: dark)");
  $("#theme").addEventListener("click", () => {
    const system = systemDark.matches ? "dark" : "light";
    const rendered = scheme.content === "light dark" ? system : scheme.content;
    const target = rendered === "dark" ? "light" : "dark";
    try {
      if (target === system) localStorage.removeItem("color-scheme");
      else localStorage.setItem("color-scheme", target);
    } catch {
      // storage blocked: still switch for this visit
    }
    scheme.content = target === system ? "light dark" : target;
  });
  addEventListener("storage", (e) => {
    if (e.key === "color-scheme") scheme.content = e.newValue ?? "light dark";
  });
}

// --- loading -----------------------------------------------------------------

function fillSelect(sel: HTMLSelectElement, options: HTMLOptionElement[], first: HTMLOptionElement): void {
  const keep = sel.value;
  sel.replaceChildren(first, ...options);
  sel.value = [...sel.options].some((o) => o.value === keep) ? keep : first.value;
}

async function loadMeta(): Promise<void> {
  [state.campaigns, state.events] = await Promise.all([
    api<Campaign[]>("/api/campaigns"),
    api<EventCount[]>("/api/events"),
  ]);
  const camp = select("#campaign");
  const first = !camp.options.length; // first load: open the newest campaign rather than none
  fillSelect(
    camp,
    state.campaigns.map((c) => new Option(c.name)),
    new Option("One-off messages", ""),
  );
  if (first && state.campaigns[0]) camp.value = state.campaigns[0].name;
  fillSelect(
    select("#f-event"),
    state.events.map((e) => new Option(`${e.name} (${String(e.count)})`, e.name)),
    new Option("Any", ""),
  );
  $("#event-list").replaceChildren(...state.events.map((e) => new Option(e.name)));
  renderTiles();
}

let loadToken = 0;
async function loadContacts(): Promise<void> {
  const token = ++loadToken;
  const params = {
    campaign: campaign(),
    q: input("#q").value.trim(),
    event: select("#f-event").value,
    status: select("#f-status").value,
    all: 1,
    size: pageSize(),
    page: state.page,
  };
  const data = await api<Page>(`/api/contacts?${query(params)}`);
  if (token !== loadToken) return; // a newer search already went out
  state.total = data.total;
  if (state.page > pageCount()) {
    state.page = pageCount();
    await loadContacts();
    return;
  }
  state.items = data.items;
  renderTable();
}

const reload = async (): Promise<void> => {
  await loadMeta();
  await Promise.all([loadContacts(), loadQueue()]);
};

// --- queue -------------------------------------------------------------------

let queueToken = 0;

/** Loads the campaign's people still to write to. Polling passes onlyIfChanged to skip idle redraws. */
async function loadQueue(onlyIfChanged = false): Promise<void> {
  const token = ++queueToken;
  const name = campaign();
  const items = name ? (await api<Page>(`/api/contacts?${query({ campaign: name, size: 0 })}`)).items : [];
  if (token !== queueToken) return; // a newer load already went out
  const before = JSON.stringify(queue.items);
  queue.items = items.filter((c) => c.status === "new" || c.status === "drafted");
  if (!queue.items.some((c) => c.id === queue.pick)) queue.pick = queue.items[0]?.id ?? null;
  if (!onlyIfChanged || JSON.stringify(queue.items) !== before) refreshQueue(-1); // never under someone typing
}

const statusOf = (c: Row): string => (queue.writing.has(c.id) ? "writing" : c.status);
const statusLabel: Record<string, string> = { new: "Waiting", drafted: "Drafted", writing: "Writing…" };
const waiting = (): Row[] => queue.items.filter((c) => c.status === "new" && !queue.writing.has(c.id));

function renderQueueHead(): void {
  const c = currentCampaign();
  const n = queue.items.length;
  say("#queue-count", c && n ? String(n) : "");
  say("#queue-title", !c ? "Queue" : n ? `${String(n)} to follow up` : "All caught up");
  say("#queue-sub", c ? `${c.name} · ${audienceText(c)}` : "");
  $("#edit-campaign").hidden = !c;
  const all = $<HTMLButtonElement>("#draft-all");
  const todo = waiting().length;
  all.hidden = !c;
  all.disabled = todo === 0 || queue.run !== null;
  all.textContent = queue.run ? "Drafting…" : todo ? `Draft all ${String(todo)}` : "All drafted";
  for (const b of document.querySelectorAll<HTMLButtonElement>("[data-layout]")) {
    b.setAttribute("aria-pressed", String(b.dataset["layout"] === state.layout));
  }
}

function renderQueue(): void {
  renderQueueHead();
  const body = $("#queue-body");
  if (!currentCampaign()) {
    body.replaceChildren(
      emptyState(
        "Pick a campaign above, or start one, to see who to write to.",
        button("New campaign", () => {
          openCampaign({});
        }),
      ),
    );
  } else if (!queue.items.length) {
    body.replaceChildren(
      emptyState("Everyone in this campaign has been messaged or skipped. Time to meet more people."),
    );
  } else {
    body.replaceChildren(state.layout === "cards" ? cardsView() : listView());
  }
}

/** After one person changes: redraw, but never under someone typing in a draft. */
function refreshQueue(changed: number): void {
  const typing = document.activeElement instanceof HTMLTextAreaElement && document.activeElement.closest(".sheet");
  if (state.layout === "list" && typing && queue.pick !== changed) {
    renderQueueHead();
    document.querySelector(".people")?.replaceWith(peopleList());
    return;
  }
  renderQueue();
}

function emptyState(text: string, ...actions: HTMLElement[]): HTMLElement {
  return el("div", { className: "empty" }, el("p", { textContent: text }), ...actions);
}

function avatar(c: Row, big = false): HTMLElement {
  const a = el("span", { className: `avatar ${statusOf(c)}${big ? " big" : ""}`, textContent: initials(c) });
  a.setAttribute("aria-hidden", "true");
  return a;
}

function who(c: Row, heading: "h2" | "strong", big = false): HTMLElement {
  const role = [c.title, c.company].filter(Boolean).join(" · ");
  const status = statusOf(c);
  return el(
    "div",
    { className: "who" },
    avatar(c, big),
    el("div", {}, el(heading, { textContent: fullName(c) }), el("small", { textContent: role })),
    el("span", { className: `badge ${status}`, textContent: statusLabel[status] ?? status }),
  );
}

function listView(): HTMLElement {
  const picked = queue.items.find((c) => c.id === queue.pick) ?? queue.items[0];
  return el("div", { className: "split" }, peopleList(), picked ? sheet(picked) : el("div"));
}

function peopleList(): HTMLElement {
  const list = el(
    "ul",
    { className: "people" },
    ...queue.items.map((c) => {
      const b = el("button", { type: "button" }, who(c, "strong"));
      b.dataset["id"] = String(c.id);
      if (c.id === queue.pick) b.setAttribute("aria-current", "true");
      b.addEventListener("click", () => {
        pick(c.id);
      });
      return el("li", {}, b);
    }),
  );
  list.setAttribute("aria-label", "People to write to");
  return list;
}

function pick(id: number): void {
  queue.pick = id;
  for (const b of document.querySelectorAll<HTMLButtonElement>(".people button")) {
    if (b.dataset["id"] === String(id)) b.setAttribute("aria-current", "true");
    else b.removeAttribute("aria-current");
  }
  const c = queue.items.find((x) => x.id === id);
  if (c) document.querySelector(".sheet")?.replaceWith(sheet(c));
}

function writingLines(): HTMLElement {
  const lines = el("div", { className: "writing-lines" }, el("span"), el("span"), el("span"), el("span"));
  lines.setAttribute("aria-hidden", "true");
  return lines;
}

function sheet(c: Row): HTMLElement {
  const facts = [
    ...c.events,
    c.context && `Context: ${c.context}`,
    c.last_contacted ? `Last messaged ${c.last_contacted}` : "Never messaged",
  ].filter(Boolean);
  const out = el(
    "article",
    { className: "sheet" },
    who(c, "h2", true),
    el("ul", { className: "chips" }, ...facts.map((t) => el("li", { textContent: t }))),
  );
  if (queue.writing.has(c.id)) out.append(writingLines());
  else if (!c.draft) out.append(...noDraftYet(c));
  else out.append(...draftEditor(c));
  return out;
}

function noDraftYet(c: Row): HTMLElement[] {
  return [
    el("p", {
      className: "muted",
      textContent: "No draft yet. Add context first to make it more personal, or draft it now.",
    }),
    el(
      "div",
      { className: "actions" },
      button("Draft now", () => draftOne(c), "go"),
      button("Add context", () => editContact(c.id)),
      button("Skip in this campaign", () => skip(c), "quiet push"),
    ),
  ];
}

function draftEditor(c: Row): HTMLElement[] {
  const channel = channelFor(c);
  const area = el("textarea", { id: "q-draft", rows: 9, value: c.draft });
  let timer: number | undefined;
  area.addEventListener("input", () => {
    c.draft = area.value;
    clearTimeout(timer);
    timer = setTimeout(() => {
      api(`/api/contacts/${String(c.id)}/message`, { campaign: c.campaign, draft: area.value, channel }).catch(
        (err: unknown) => {
          say("#progress", `Your edit wasn't saved: ${errorText(err)}`);
        },
      );
    }, 600);
  });
  area.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      send(c).catch((err: unknown) => {
        say("#progress", errorText(err));
      });
    }
  });
  area.setAttribute("aria-keyshortcuts", "Meta+Enter Control+Enter");
  return [
    el(
      "div",
      { className: "field" },
      el("label", {
        htmlFor: "q-draft",
        textContent: `${channel === "email" ? "Email" : "LinkedIn message"} · edits save as you type`,
      }),
      ...(channel === "email" ? [envelope(c)] : []),
      area,
    ),
    el(
      "div",
      { className: "actions" },
      button(channel === "email" ? "Open in Gmail" : "Copy and open LinkedIn", () => send(c), "strong"),
      button("Mark sent", () => markSent(c)),
      button("Redo draft", () => draftOne(c)),
      button("Skip in this campaign", () => skip(c), "quiet push"),
    ),
  ];
}

// envelope shows who an email goes to and who is copied, as Gmail will fill them in.
function envelope(c: Row): HTMLElement {
  const lines = [`To: ${[c.email || "no email address yet", c.also_to].filter(Boolean).join(", ")}`];
  if (c.cc) lines.push(`CC: ${c.cc}`);
  return el("p", { className: "envelope muted", textContent: lines.join("\n") });
}

function cardsView(): HTMLElement {
  return el("ul", { className: "cards" }, ...queue.items.map(card));
}

function card(c: Row): HTMLElement {
  const li = el("li", { className: "card" }, who(c, "h2"));
  if (queue.writing.has(c.id)) {
    li.append(writingLines());
  } else if (c.draft) {
    li.append(
      ...(channelFor(c) === "email" ? [envelope(c)] : []),
      el("p", { className: "excerpt", textContent: c.draft }),
      el(
        "div",
        { className: "actions" },
        button(channelFor(c) === "email" ? "Open in Gmail" : "Copy and open", () => send(c), "strong"),
        button("Edit", () => {
          queue.pick = c.id;
          setLayout("list");
          document.querySelector<HTMLTextAreaElement>("#q-draft")?.focus();
        }),
        button("Redo", () => draftOne(c)),
      ),
    );
  } else {
    li.append(
      el("p", {
        className: "excerpt muted",
        textContent: "In line for a draft. Add context first to make it more personal.",
      }),
      el(
        "div",
        { className: "actions" },
        button("Add context", () => editContact(c.id)),
        button("Draft now", () => draftOne(c), "go"),
      ),
    );
  }
  return li;
}

function replaceItem(row: Row): void {
  const i = queue.items.findIndex((c) => c.id === row.id);
  if (i >= 0) queue.items[i] = row;
}

function removeItem(c: Row): void {
  const i = queue.items.findIndex((x) => x.id === c.id);
  if (i < 0) return; // already gone, say after a reload
  queue.items.splice(i, 1);
  if (queue.pick === c.id) queue.pick = (queue.items[i] ?? queue.items[i - 1])?.id ?? null;
  renderQueue();
}

type DraftResult = "ok" | "failed" | "stopped";

async function draftOne(c: Row, signal?: AbortSignal): Promise<DraftResult> {
  const id = c.id;
  queue.writing.add(id);
  refreshQueue(id);
  try {
    replaceItem(await api<Row>(`/api/contacts/${String(id)}/draft`, { campaign: c.campaign }, signal));
    if (!signal) void loadContacts(); // a run reloads once at the end
    return "ok";
  } catch (err) {
    if (signal?.aborted) return "stopped";
    say("#progress", errorText(err));
    return "failed";
  } finally {
    queue.writing.delete(id);
    refreshQueue(id);
  }
}

async function draftAll(): Promise<void> {
  await draftMany(waiting());
}

// draftMany writes (or rewrites) the drafts of the given people, four at a time.
async function draftMany(todo: Row[]): Promise<void> {
  if (!todo.length || queue.run) return;
  const tool = await api<Settings>("/api/settings");
  if (!tool.agent && !tool.detected) {
    await api("/api/ask-claude", { campaign: todo[0]?.campaign });
    say(
      "#progress",
      "No AI tool on this computer to run, so Claude Desktop will do it: the request is copied, paste it into a new chat there. Drafts appear here as Claude writes them. (Connect Claude Desktop in Settings first.)",
    );
    return;
  }
  const run = new AbortController();
  queue.run = run;
  const total = todo.length;
  let done = 0;
  let failed = 0;
  const show = (): void => {
    say("#run-done", String(done));
    say("#run-total", String(total));
    Object.assign($<HTMLProgressElement>("#run-progress"), { max: total, value: done });
    say("#run-text", `${String(queue.writing.size)} writing now${failed ? ` · ${String(failed)} failed` : ""}`);
  };
  const worker = async (): Promise<void> => {
    for (let c = todo.shift(); c !== undefined && !run.signal.aborted; c = todo.shift()) {
      const result = await draftOne(c, run.signal);
      if (result === "stopped") return;
      if (result === "failed") failed++;
      done++;
      show();
    }
  };
  $("#run").hidden = false;
  say("#progress", "");
  show();
  await Promise.all(Array.from({ length: 4 }, worker)); // same as the CLI's 4 workers
  queue.run = null;
  $("#run").hidden = true;
  const failures = failed ? `, ${String(failed)} failed (try those one by one)` : "";
  say("#progress", `${run.signal.aborted ? "Stopped" : "Finished"}: ${String(done - failed)} drafted${failures}.`);
  refreshQueue(-1); // never under someone typing
  void loadContacts();
}

async function send(c: Row): Promise<void> {
  if (!c.draft.trim()) {
    say("#progress", "Write or draft a message first.");
    return;
  }
  const channel = channelFor(c);
  const saved = await api<Row>(`/api/contacts/${String(c.id)}/message`, {
    campaign: c.campaign,
    channel,
    draft: c.draft,
    status: "drafted",
  });
  if (!saved.send_url) {
    say(
      "#progress",
      `No ${channel === "email" ? "email address" : "LinkedIn profile URL"} for ${fullName(c)} yet. Add it in Contacts.`,
    );
    return;
  }
  replaceItem(await handOver(saved));
  say(
    "#progress",
    channel === "linkedin"
      ? `Copied. On ${c.first_name || "their"}'s profile, click Message, paste and send. Then press Mark sent.`
      : "Opened in Gmail. Send it there, then press Mark sent.",
  );
}

/** The app copies the LinkedIn draft and opens LinkedIn or Gmail: the same in a tab and in the desktop window. */
const handOver = (c: Row): Promise<Row> => api<Row>(`/api/contacts/${String(c.id)}/send`, { campaign: c.campaign });

async function markSent(c: Row): Promise<void> {
  await api(`/api/contacts/${String(c.id)}/sent`, { campaign: c.campaign });
  say("#progress", `Marked ${fullName(c)} as sent.`);
  removeItem(c);
  void loadContacts();
}

async function skip(c: Row): Promise<void> {
  await api(`/api/contacts/${String(c.id)}/message`, { campaign: c.campaign, status: "skipped" });
  say(
    "#progress",
    `Skipped ${fullName(c)} in ${c.campaign} only: other campaigns still include them. To undo, open them in Contacts and press Back in the queue.`,
  );
  removeItem(c);
  void loadContacts();
}

/** Switches the queue layout and remembers it, here and in Settings. */
function setLayout(layout: Layout): void {
  state.layout = layout;
  prefs.set("queue-layout", layout);
  select("#s-layout").value = layout;
  renderQueue();
}

const editContact = openPerson;

function setupQueue(): void {
  for (const b of document.querySelectorAll<HTMLButtonElement>("[data-layout]")) {
    b.addEventListener("click", () => {
      setLayout(b.dataset["layout"] === "cards" ? "cards" : "list");
    });
  }
  $("#draft-all").addEventListener("click", () => void draftAll());
  $("#run-cancel").addEventListener("click", () => queue.run?.abort());
}

// --- campaigns & events view ---------------------------------------------------

function setCampaign(name: string): void {
  const camp = select("#campaign");
  camp.value = name;
  camp.dispatchEvent(new Event("change"));
}

function renderTiles(): void {
  const campaigns = state.campaigns.map((c) =>
    el(
      "li",
      {},
      el("h2", { textContent: c.name }),
      el("p", { className: "muted", textContent: audienceText(c) }),
      el("p", { className: "brief", textContent: c.brief || "No brief yet." }),
      el(
        "div",
        { className: "actions" },
        button(
          "Open queue",
          () => {
            setCampaign(c.name);
            goTo("queue");
          },
          "strong",
        ),
        button("Edit", () => {
          openCampaign(c);
        }),
      ),
    ),
  );
  $("#campaign-cards").replaceChildren(
    ...(campaigns.length
      ? campaigns
      : [el("li", { textContent: "No campaigns yet. Start one for an event, or for everyone you've met this year." })]),
  );
  const events = state.events.map((e) =>
    el(
      "li",
      {},
      el("h3", { textContent: e.name }),
      el("p", { className: "muted", textContent: `${String(e.count)} people` }),
      el(
        "div",
        { className: "actions" },
        button("Show people", () => {
          select("#f-event").value = e.name;
          state.page = 1;
          void loadContacts();
          goTo("contacts");
        }),
        button("Start campaign", () => {
          openCampaign({ event: e.name });
        }),
      ),
    ),
  );
  $("#event-cards").replaceChildren(
    ...(events.length ? events : [el("li", { textContent: "No events yet. Tag people when you import them." })]),
  );
}

// --- contacts table --------------------------------------------------------------

let lastChecked = -1; // row index of the last checkbox clicked, for shift-click ranges

function rowCheckbox(c: Row): HTMLTableCellElement {
  const check = el("input", { type: "checkbox", checked: state.selected.has(c.id) });
  check.setAttribute("aria-label", `Select ${fullName(c)}`);
  check.addEventListener("click", (e) => {
    const at = state.items.findIndex((x) => x.id === c.id);
    // shift-click selects (or clears) every row between this one and the last one clicked
    const from = e.shiftKey && lastChecked >= 0 ? Math.min(lastChecked, at) : at;
    const to = e.shiftKey && lastChecked >= 0 ? Math.max(lastChecked, at) : at;
    for (const x of state.items.slice(from, to + 1)) {
      if (check.checked) state.selected.add(x.id);
      else state.selected.delete(x.id);
    }
    lastChecked = at;
    if (from === to) renderBulk();
    else renderTable();
  });
  return el("td", { className: "check" }, el("label", { className: "hit" }, check));
}

function tableRow(c: Row): HTMLTableRowElement {
  const open = el("button", { type: "button", className: "name-button", textContent: fullName(c) });
  open.addEventListener("click", () => {
    openPerson(c.id);
  });
  const tags = c.events.map((e) => el("span", { className: "tag", textContent: e }));
  const row = el(
    "tr",
    {},
    rowCheckbox(c),
    el("th", { scope: "row" }, open, el("small", { textContent: c.title })),
    el("td", { textContent: c.company }),
    el("td", {}, el("span", { className: "tags" }, ...tags)),
    // "new" would also show for everyone outside the campaign; only what happened is worth a label
    el("td", {}, c.status === "new" ? "" : el("span", { className: `status ${c.status}`, textContent: c.status })),
  );
  const company = row.cells[2];
  const status = row.cells[4];
  if (company) company.dataset["label"] = "Company";
  if (status) status.dataset["label"] = "Status";
  if (state.current?.id === c.id) row.setAttribute("aria-current", "true");
  // the name button serves keyboard users; this makes the rest of the row a click target too
  row.addEventListener("click", (e) => {
    const target = e.target instanceof Element ? e.target : null;
    if (target?.closest(".check, .name-button") || getSelection()?.toString()) return;
    openPerson(c.id);
  });
  return row;
}

function renderTable(): void {
  say("#count", `(${String(state.total)})`);
  const scope = campaign() ? `in ${campaign()}` : "of one-off messages";
  say("#status-col", `Status ${scope}`);
  say("#f-status-label", `Status ${scope}`);
  $("#empty").hidden = state.total > 0;
  $("#rows").replaceChildren(...state.items.map(tableRow));
  say("#page-info", state.total ? `Page ${String(state.page)} of ${String(pageCount())}` : "");
  $<HTMLButtonElement>("#prev").disabled = state.page <= 1;
  $<HTMLButtonElement>("#next").disabled = state.page >= pageCount();
  renderBulk();
}

function renderBulk(): void {
  const { selected, items } = state;
  $("#bulk").hidden = selected.size === 0;
  say("#selected-count", `${String(selected.size)} selected`);
  const c = campaign();
  const redraft = $<HTMLButtonElement>("#bulk-draft");
  redraft.hidden = !c;
  delete redraft.dataset["armed"];
  redraft.textContent = `Draft again in ${c}`;
  const onPage = items.filter((c) => selected.has(c.id)).length;
  const all = input("#select-page");
  all.checked = items.length > 0 && onPage === items.length;
  all.indeterminate = onPage > 0 && onPage < items.length;
}

async function bulkTag(remove: boolean): Promise<void> {
  const event = input("#bulk-event").value.trim();
  if (!event) {
    say("#progress", "Type an event name to tag the selected people with.");
    return;
  }
  const count = state.selected.size;
  await api("/api/tag", { ids: [...state.selected], event, remove });
  say("#progress", `${remove ? "Removed" : "Tagged"} ${String(count)} people ${remove ? "from" : "with"} ${event}.`);
  state.selected.clear();
  await reload();
  if (state.current) await openContact(state.current.id);
}

// redraft writes new drafts for the selected people in the open campaign. Drafts you may have
// edited are replaced, so the first click asks, and a second click within a few seconds does it.
async function redraft(button: HTMLButtonElement): Promise<void> {
  const rows = state.items.filter((c) => state.selected.has(c.id)).map((c) => ({ ...c, campaign: campaign() }));
  const drafted = rows.filter((c) => c.draft.trim()).length;
  if (drafted && !button.dataset["armed"]) {
    button.dataset["armed"] = "1";
    button.textContent = `Replace ${String(drafted)} draft${drafted === 1 ? "" : "s"}? Click again`;
    setTimeout(renderBulk, 5000);
    return;
  }
  state.selected.clear();
  renderTable();
  location.hash = "#/queue"; // the run's progress, and the new drafts, are there
  await draftMany(rows);
}

async function changePage(delta: number): Promise<void> {
  state.page += delta;
  try {
    await loadContacts();
    $("#contacts-title").focus();
  } catch (err) {
    state.page -= delta;
    throw err;
  }
}

function setupTable(): void {
  input("#select-page").addEventListener("change", (e) => {
    const checked = e.target instanceof HTMLInputElement && e.target.checked;
    for (const c of state.items) {
      if (checked) state.selected.add(c.id);
      else state.selected.delete(c.id);
    }
    renderTable();
  });
  $("#bulk-tag").addEventListener("click", () => void bulkTag(false));
  $("#bulk-untag").addEventListener("click", () => void bulkTag(true));
  $("#bulk-draft").addEventListener("click", (e) => {
    if (e.currentTarget instanceof HTMLButtonElement) void redraft(e.currentTarget);
  });
  $("#bulk-clear").addEventListener("click", () => {
    state.selected.clear();
    renderTable();
  });
  let searchTimer: number | undefined;
  input("#q").addEventListener("input", () => {
    clearTimeout(searchTimer);
    searchTimer = setTimeout(() => {
      state.page = 1;
      void loadContacts();
    }, 200);
  });
  for (const id of ["#f-event", "#f-status", "#size"]) {
    $(id).addEventListener("change", () => {
      state.page = 1;
      void loadContacts();
    });
  }
  $("#prev").addEventListener("click", () => void changePage(-1));
  $("#next").addEventListener("click", () => void changePage(1));
}

// --- contact detail -----------------------------------------------------------

const fetchContact = (id: number): Promise<Row> =>
  api<Row>(`/api/contacts/${String(id)}?${query({ campaign: campaign() })}`);

async function openContact(id: number, focus = false): Promise<void> {
  renderContact(await fetchContact(id), focus);
}

function renderChips(view: ParentNode, c: Draftable): void {
  $("#chips", view).replaceChildren(
    ...c.events.map((name) => {
      const remove = el("button", { type: "button", textContent: "×" });
      remove.setAttribute("aria-label", `Remove ${name}`);
      remove.addEventListener("click", () => void changeEvent(c, name, true));
      return el("li", {}, el("span", { textContent: name }), remove);
    }),
  );
  const addEvent = (): void => void changeEvent(c, input("#add-event").value.trim(), false);
  $("#add-event-btn", view).addEventListener("click", addEvent);
  input("#add-event", view).addEventListener("keydown", (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      addEvent();
    }
  });
}

async function changeEvent(c: Draftable, name: string, remove: boolean): Promise<void> {
  if (!name) return;
  if (c.id === undefined) {
    // unsaved contact: keep tags locally until Save
    const events = remove ? c.events.filter((e) => e !== name) : [...new Set([...c.events, name])];
    renderContact({ ...c, ...formValues($<HTMLFormElement>("#contact-form")), events });
    return;
  }
  await api("/api/tag", { ids: [c.id], event: name, remove });
  await reload();
  renderContact(await fetchContact(c.id));
  input("#add-event").focus();
  say("#detail-status", `${remove ? "Removed" : "Added"} ${name}.`);
}

function wireContactForm(view: ParentNode, c: Draftable): void {
  const form = $<HTMLFormElement>("#contact-form", view);
  fillForm(form, c);
  $("#create-actions", view).hidden = c.id !== undefined;
  form.addEventListener("submit", (e) => {
    e.preventDefault(); // saved contacts save field by field
    if (c.id === undefined) void createContact(form, c);
  });
  if (state.current) autosave(form, state.current);
}

async function createContact(form: HTMLFormElement, c: Draftable): Promise<void> {
  const saved = await api<Row>("/api/contacts", { ...formValues(form), events: c.events });
  await reload();
  renderContact(saved);
  history.replaceState(null, "", `#/contacts/${String(saved.id)}`);
  say("#detail-status", saved.created === false ? "Already in your contacts: merged into the existing one." : "Added.");
}

const fieldLabels: Record<string, string> = {
  first_name: "First name",
  last_name: "Last name",
  email: "Email",
  also_to: "Also to",
  cc: "CC",
  title: "Job title",
  company: "Company",
  linkedin_url: "LinkedIn profile",
  connected_on: "Connected on",
  notes: "Notes",
  context: "Context",
};
const fieldValue = (c: object, name: string): string => {
  const v: unknown = Reflect.get(c, name);
  return typeof v === "string" ? v : "";
};
type Editable = HTMLInputElement | HTMLTextAreaElement;
const editable = (t: EventTarget | null): t is Editable =>
  (t instanceof HTMLInputElement || t instanceof HTMLTextAreaElement) && t.name !== "";

/** A saved contact saves each field shortly after you stop typing, and when you leave it. */
function autosave(form: HTMLFormElement, c: Row): void {
  const timers = new Map<string, number>();
  const save = async (field: Editable): Promise<void> => {
    clearTimeout(timers.get(field.name));
    timers.delete(field.name);
    if (field.value === fieldValue(c, field.name)) return;
    mark(field, "Saving…");
    try {
      const saved = await api<Row>(`/api/contacts/${String(c.id)}`, { [field.name]: field.value });
      Reflect.set(c, field.name, fieldValue(saved, field.name));
      if (document.activeElement !== field) field.value = fieldValue(saved, field.name); // e.g. a tidied LinkedIn URL
      mark(field, "Saved");
      say("#detail-title", fullName(c));
      void loadContacts();
      void loadHistory(c);
    } catch (err) {
      mark(field, `Not saved: ${errorText(err)}`, true);
    }
  };
  form.addEventListener("input", (e) => {
    const field = e.target;
    if (!editable(field)) return;
    clearTimeout(timers.get(field.name));
    timers.set(
      field.name,
      setTimeout(() => void save(field), 700),
    );
  });
  form.addEventListener("change", (e) => {
    if (editable(e.target)) void save(e.target);
  });
}

/** The small "Saved" next to a field's label. */
function mark(field: Editable, text: string, error = false): void {
  const box = field.closest(".field");
  if (!box) return;
  let note = box.querySelector<HTMLElement>(".saved");
  if (!note) {
    note = el("span", { className: "saved" });
    note.setAttribute("aria-live", "polite");
    box.append(note);
  }
  note.textContent = text;
  note.classList.toggle("error", error);
  clearTimeout(Number(note.dataset["timer"]));
  if (text === "Saved") {
    const done = note;
    done.dataset["timer"] = String(
      setTimeout(() => {
        done.textContent = "";
      }, 2500),
    );
  }
}

const when = (at: string): string =>
  new Date(`${at.replace(" ", "T")}Z`).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

/** Earlier values of the contact's fields, each with a way to put it back. */
async function loadHistory(c: Row): Promise<void> {
  const changes = await api<Change[]>(`/api/contacts/${String(c.id)}/history`);
  const box = document.querySelector<HTMLDetailsElement>("#history-box");
  if (!box || state.current?.id !== c.id) return; // someone else is open by now
  const shown = changes.filter((x) => x.old !== fieldValue(c, x.field)); // restoring that would change nothing
  box.hidden = shown.length === 0;
  $("#history").replaceChildren(
    ...shown.map((x) =>
      el(
        "li",
        {},
        el("p", { className: "muted", textContent: `${fieldLabels[x.field] ?? x.field} · ${when(x.at)}` }),
        el("p", { className: "old", textContent: x.old || "(empty)" }),
        button("Restore", () => restore(c, x)),
      ),
    ),
  );
}

async function restore(c: Row, x: Change): Promise<void> {
  renderContact(await api<Row>(`/api/contacts/${String(c.id)}`, { [x.field]: x.old }));
  say("#detail-status", `Restored the earlier ${(fieldLabels[x.field] ?? x.field).toLowerCase()}.`);
  void loadContacts();
}

const sendLabel = (channel: string): string => (channel === "email" ? "Open in Gmail" : "Copy and open LinkedIn");

function wireMessage(view: ParentNode, c: Row): void {
  const channel = select("#d-channel", view);
  channel.value = channelFor(c);
  textarea("#draft", view).value = c.draft;
  $("#msg-title", view).textContent = campaign() ? `Message for ${campaign()}` : "One-off message";
  $("#send-btn", view).textContent = sendLabel(channel.value);
  channel.addEventListener("change", () => {
    $("#send-btn").textContent = sendLabel(channel.value);
  });
  $<HTMLButtonElement>("#draft-btn", view).addEventListener("click", (e) => void draftInDetail(c, e.currentTarget));
  $("#send-btn", view).addEventListener("click", () => void sendFromDetail(c));
  $("#sent-btn", view).addEventListener("click", () => void markSentFromDetail(c));
  const unskip = $("#unskip-btn", view);
  unskip.hidden = c.status !== "skipped" || !campaign();
  unskip.addEventListener("click", () => void backInQueue(c));
}

async function backInQueue(c: Row): Promise<void> {
  renderContact(await api<Row>(`/api/contacts/${String(c.id)}/message`, { status: c.draft ? "drafted" : "new" }));
  say("#detail-status", `Back in the queue for ${campaign()}.`);
  void loadContacts();
  void loadQueue();
}

async function draftInDetail(c: Row, button: EventTarget | null): Promise<void> {
  const btn = button instanceof HTMLButtonElement ? button : null;
  if (btn) btn.disabled = true;
  say("#detail-status", "Drafting with your AI tool, this takes about half a minute…");
  try {
    const drafted = await api<Row>(`/api/contacts/${String(c.id)}/draft`, { channel: select("#d-channel").value });
    renderContact(drafted);
    textarea("#draft").focus();
    say("#detail-status", "Draft ready. Read it through before sending.");
    void loadContacts();
    void loadQueue();
  } catch (err) {
    if (btn) btn.disabled = false;
    throw err;
  }
}

async function sendFromDetail(c: Row): Promise<void> {
  const channel = select("#d-channel").value;
  const draft = textarea("#draft").value;
  if (!draft.trim()) {
    say("#detail-status", "Write or draft a message first.");
    return;
  }
  // save edits first so the Gmail link and the clipboard carry the final text
  const status = c.status === "sent" ? "sent" : "drafted";
  const saved = await api<Row>(`/api/contacts/${String(c.id)}/message`, { channel, draft, status });
  if (!saved.send_url) {
    say("#detail-status", "No email address or LinkedIn profile URL for this person.");
    return;
  }
  state.current = await handOver(saved);
  say(
    "#detail-status",
    channel === "linkedin"
      ? "Draft copied. On their profile, click Message, paste and send, then come back and mark it sent."
      : "Opened in Gmail. Send it there, then mark it sent here.",
  );
}

async function markSentFromDetail(c: Row): Promise<void> {
  renderContact(await api<Row>(`/api/contacts/${String(c.id)}/sent`, {}));
  say("#detail-status", "Marked sent.");
  void loadContacts();
  void loadQueue();
}

function renderContact(c: Draftable, focus = false): void {
  state.current = c.id === undefined ? null : (c as Row); // saved contacts have every field
  const view = $<HTMLTemplateElement>("#contact-tpl").content.cloneNode(true);
  if (!(view instanceof DocumentFragment)) return;
  $("#detail-title", view).textContent = c.id === undefined ? "New contact" : fullName(c);
  const role = [c.title, c.company].filter(Boolean).join(" at ");
  $("#detail-sub", view).textContent = role + (c.last_contacted ? ` · last contacted ${c.last_contacted}` : "");
  wireContactForm(view, c);
  renderChips(view, c);
  const message = $(".message", view);
  message.hidden = state.current === null;
  if (state.current) wireMessage(view, state.current);
  $("#detail").replaceChildren(view);
  if (state.current) void loadHistory(state.current);
  for (const row of $<HTMLTableSectionElement>("#rows").rows) {
    row.toggleAttribute("aria-current", false);
  }
  const index = state.items.findIndex((x) => x.id === c.id);
  $<HTMLTableSectionElement>("#rows").rows[index]?.setAttribute("aria-current", "true");
  if (focus) $("#detail-title").focus();
}

// --- dialogs -----------------------------------------------------------------

function setupImport(): void {
  const dialog = $<HTMLDialogElement>("#import-dialog");
  $("#open-import").addEventListener("click", () => {
    $<HTMLFormElement>("#import-form").reset();
    say("#import-dialog .form-error", "");
    dialog.showModal();
  });
  $<HTMLFormElement>("#import-form").addEventListener("submit", (e) => {
    e.preventDefault();
    void runImport(dialog);
  });
}

async function runImport(dialog: HTMLDialogElement): Promise<void> {
  const file = input("#import-file").files?.[0];
  if (!file) return;
  try {
    const r = await api<ImportResult>("/api/import", { csv: await file.text(), event: input("#import-event").value });
    dialog.close();
    say(
      "#progress",
      `Imported: ${String(r.added)} added, ${String(r.merged)} merged into people you already had, ${String(r.skipped)} skipped (no name or email).`,
    );
    await reload();
  } catch (err) {
    say("#import-dialog .form-error", errorText(err));
  }
}

function openCampaign(c: Partial<Campaign>): void {
  const form = $<HTMLFormElement>("#campaign-form");
  form.reset();
  fillForm(form, c);
  const name = input("#c-name");
  name.readOnly = Boolean(c.name); // renaming would orphan the campaign's messages
  say("#campaign-title", c.name ? `Edit ${c.name}` : "New campaign");
  say("#campaign-dialog .form-error", "");
  $<HTMLDialogElement>("#campaign-dialog").showModal();
  (c.name ? textarea("#c-brief") : name).focus();
}

function setupCampaigns(): void {
  $("#new-campaign").addEventListener("click", () => {
    openCampaign({});
  });
  $("#edit-campaign").addEventListener("click", () => {
    openCampaign(currentCampaign() ?? {});
  });
  $<HTMLFormElement>("#campaign-form").addEventListener("submit", (e) => {
    e.preventDefault();
    void saveCampaign(e.currentTarget);
  });
  select("#campaign").addEventListener("change", () => {
    queue.run?.abort(); // a run belongs to the campaign it started in
    state.page = 1;
    queue.pick = null;
    say("#progress", "");
    void loadQueue();
    void loadContacts();
    if (state.current) void openContact(state.current.id);
  });
}

async function saveCampaign(form: EventTarget | null): Promise<void> {
  if (!(form instanceof HTMLFormElement)) return;
  try {
    const saved = await api<Campaign>("/api/campaigns", formValues(form));
    $<HTMLDialogElement>("#campaign-dialog").close();
    await loadMeta();
    setCampaign(saved.name);
  } catch (err) {
    say("#campaign-dialog .form-error", errorText(err));
  }
}

// --- settings ----------------------------------------------------------------

function setupSettings(): void {
  const form = $<HTMLFormElement>("#settings-form");
  const preset = select("#s-preset");
  preset.addEventListener("change", () => {
    if (preset.value) input("#s-agent").value = preset.value;
  });
  $("#s-test").addEventListener("click", () => void testAgent());
  $("#connect-desktop").addEventListener("click", () => void connect("claude-desktop"));
  const auto = input("#s-auto-update");
  auto.addEventListener("change", () => {
    api<Updates>("/api/updates", { auto: auto.checked }).then(showUpdates, (err: unknown) => {
      say("#update-status", errorText(err));
    });
  });
  $("#connect-code").addEventListener("click", () => void connect("claude-code"));
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    void saveSettings(form);
  });
  const home = select("#s-home");
  const layout = select("#s-layout");
  home.value = isView(prefs.get("home")) ? prefs.get("home") : "queue";
  layout.value = state.layout;
  home.addEventListener("change", () => {
    prefs.set("home", home.value);
  });
  layout.addEventListener("change", () => {
    setLayout(layout.value === "cards" ? "cards" : "list");
  });
}

interface Updates {
  version: string;
  auto: boolean;
  ready: string;
}

function showUpdates(u: Updates): void {
  input("#s-auto-update").checked = u.auto;
  const version = u.version === "dev" ? "a development build (it doesn't update)" : `version ${u.version}`;
  say(
    "#update-status",
    `This is ${version}.${u.auto && u.ready ? ` Version ${u.ready} is ready: it installs when you quit.` : ""}`,
  );
}

async function loadSettings(): Promise<void> {
  showUpdates(await api<Updates>("/api/updates"));
  const s = await api<Settings>("/api/settings");
  fillForm($<HTMLFormElement>("#settings-form"), s);
  const preset = select("#s-preset");
  preset.replaceChildren(
    new Option(`Auto-detect (${s.detected || "none found"})`, ""),
    ...s.presets.map((p) => new Option(`${p.label}: ${p.command}`, p.command)),
  );
  preset.value = s.presets.some((p) => p.command === s.agent) ? s.agent : "";
  say("#settings .form-error", "");
  say("#s-test-result", "");
}

async function testAgent(): Promise<void> {
  say("#s-test-result", "Asking your AI tool to reply…");
  try {
    const r = await api<{ reply: string }>("/api/settings/test", { agent: input("#s-agent").value });
    say("#s-test-result", `Works. It replied: ${r.reply}`);
  } catch (err) {
    say("#s-test-result", errorText(err));
  }
}

async function connect(app: "claude-desktop" | "claude-code"): Promise<void> {
  say("#connect-result", "Connecting…");
  try {
    await api(`/api/connect/${app}`, {});
    say(
      "#connect-result",
      app === "claude-desktop"
        ? "Claude Desktop should now ask you to install reprise: press Install. Nothing happened? Install Claude Desktop from claude.ai/download first."
        : "Done. In Claude Code, ask for example: draft follow-ups for my new contacts in reprise.",
    );
  } catch (err) {
    say("#connect-result", errorText(err));
  }
}

async function saveSettings(form: HTMLFormElement): Promise<void> {
  try {
    await api("/api/settings", formValues(form));
    say("#settings .form-error", "");
    say("#progress", "Drafting settings saved.");
  } catch (err) {
    say("#settings .form-error", errorText(err));
  }
}

// --- keyboard -------------------------------------------------------------------

/** True when keys belong to a field being typed in, so shortcuts must leave them alone. */
const typing = (t: EventTarget | null): boolean =>
  t instanceof HTMLTextAreaElement ||
  t instanceof HTMLSelectElement ||
  (t instanceof HTMLInputElement && !["checkbox", "radio", "button", "submit"].includes(t.type)) ||
  (t instanceof HTMLElement && t.isContentEditable);

const focusIn = (item: Element | undefined): void => {
  const target = item?.matches("button, a") ? item : item?.querySelector("button, a");
  if (target instanceof HTMLElement) target.focus();
};

/** Arrow keys move between the items in a container: tabs, people, rows or cards. */
function arrows(container: HTMLElement, items: string, prev: string[], next: string[]): void {
  container.addEventListener("keydown", (e) => {
    if (typing(e.target) || e.altKey || e.metaKey || e.ctrlKey || !(e.target instanceof Node)) return;
    const all = [...container.querySelectorAll(items)];
    const i = all.findIndex((x) => x.contains(e.target as Node));
    const step = prev.includes(e.key) ? -1 : next.includes(e.key) ? 1 : 0;
    if (i < 0 || !step) return;
    e.preventDefault();
    focusIn(all[Math.min(all.length - 1, Math.max(0, i + step))]);
  });
}

/** The first thing to land on with the arrow keys in the current view. */
function firstItem(): Element | undefined {
  const view = currentView();
  if (view === "queue") return document.querySelector(".people [aria-current], .card") ?? undefined;
  if (view === "contacts") return document.querySelector("#rows .name-button") ?? undefined;
  return undefined;
}

/** Esc from a draft or a contact's details returns to where you were in the list. */
function backToList(t: EventTarget | null): boolean {
  if (!(t instanceof Element)) return false;
  const to = t.closest(".sheet")
    ? document.querySelector(".people [aria-current]")
    : t.closest("#detail")
      ? document.querySelector("#rows tr[aria-current] .name-button")
      : null;
  if (to instanceof HTMLElement) to.focus();
  return to !== null;
}

function shortcut(e: KeyboardEvent): boolean {
  const back = (e.metaKey || e.ctrlKey) && e.key === "[";
  const forward = (e.metaKey || e.ctrlKey) && e.key === "]";
  if (back || forward) {
    if (back) history.back();
    else history.forward();
    return true;
  }
  if (e.key === "Escape") return backToList(e.target);
  if (typing(e.target) || e.metaKey || e.ctrlKey) return false;
  if (e.altKey) {
    if (e.key === "ArrowLeft") history.back();
    else if (e.key === "ArrowRight") history.forward();
    return e.key === "ArrowLeft" || e.key === "ArrowRight";
  }
  const view = VIEWS[Number(e.key) - 1];
  if (view && e.key.length === 1) goTo(view);
  else if (e.key === "/") showAndFocus("contacts", "#q");
  else if (e.key === "?") showAndFocus("settings", "#shortcuts");
  else if (e.key === "ArrowDown" && (e.target === document.body || (e.target as Element).matches("h1"))) {
    focusIn(firstItem());
  } else return false;
  return true;
}

function setupKeys(): void {
  addEventListener("keydown", (e) => {
    if (e.defaultPrevented || document.querySelector("dialog[open]")) return;
    if (shortcut(e)) e.preventDefault();
  });
  arrows($(".views"), "a", ["ArrowLeft"], ["ArrowRight"]);
  arrows($("#rows"), ".name-button", ["ArrowUp"], ["ArrowDown"]);
  const queueBody = $("#queue-body");
  arrows(queueBody, ".people button", ["ArrowUp"], ["ArrowDown"]);
  arrows(queueBody, ".card", ["ArrowLeft", "ArrowUp"], ["ArrowRight", "ArrowDown"]);
  // moving through the queue shows each person's draft; → goes into it
  queueBody.addEventListener("focusin", (e) => {
    const b = e.target instanceof Element ? e.target.closest<HTMLElement>(".people button") : null;
    const id = Number(b?.dataset["id"]);
    if (id && id !== queue.pick) pick(id);
  });
  queueBody.addEventListener("keydown", (e) => {
    if (e.key !== "ArrowRight" || !(e.target instanceof Element) || !e.target.closest(".people")) return;
    e.preventDefault();
    const sheet = document.querySelector(".sheet");
    (sheet?.querySelector<HTMLElement>("#q-draft") ?? sheet?.querySelector<HTMLElement>("button"))?.focus();
  });
  $("#rows").addEventListener("keydown", (e) => {
    if (e.key === "ArrowRight" && e.target instanceof HTMLElement && e.target.matches(".name-button")) {
      e.preventDefault();
      e.target.click();
    }
  });
}

// --- live updates: drafts saved by Claude or the CLI show up on their own ------

/** The data version the page shows; -1 until the first load. */
let seenVersion = -1;
const dataVersion = async (): Promise<number> => (await api<{ version: number }>("/api/version")).version;

/** Reads the version before loading, so a change made while the page loads is still picked up. */
async function firstLoad(): Promise<void> {
  seenVersion = await dataVersion();
  await reload();
  const { id } = route();
  if (id !== null) await openContact(id);
}

async function checkForChanges(): Promise<void> {
  if (seenVersion < 0 || document.hidden || queue.run) return;
  const version = await dataVersion();
  if (version === seenVersion) return;
  seenVersion = version;
  await loadMeta();
  await loadQueue(true);
  void loadContacts();
}

// --- start -------------------------------------------------------------------

function start(): void {
  setupTheme();
  setupViews();
  setupQueue();
  setupTable();
  setupImport();
  setupCampaigns();
  setupSettings();
  setupKeys();
  for (const b of document.querySelectorAll("[data-close]")) {
    b.addEventListener("click", () => b.closest("dialog")?.close());
  }
  $("#new-contact").addEventListener("click", () => {
    renderContact({ events: [], status: "new" }, true);
  });
  // anything that fails without its own handler still tells you why
  addEventListener("unhandledrejection", (e: PromiseRejectionEvent) => {
    say("#progress", errorText(e.reason));
  });
  void firstLoad();
  const check = (): void => {
    checkForChanges().catch(() => undefined); // offline for a moment: try again next time
  };
  setInterval(check, 3000);
  document.addEventListener("visibilitychange", check);
}

start();
