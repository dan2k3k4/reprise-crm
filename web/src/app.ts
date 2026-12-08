// reprise web app. DOM is built with textContent and element APIs only: the CSP enforces Trusted
// Types, so any innerHTML would throw.

interface Row {
  id: number;
  first_name: string;
  last_name: string;
  email: string;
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
  status: "new" | "drafted" | "sent";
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
  presets: Preset[];
  detected: string;
}
interface ImportResult {
  added: number;
  merged: number;
  skipped: number;
}
type Draftable = Pick<Row, "events"> & Partial<Row>;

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

function say(selector: string, text: string): void {
  const node = document.querySelector(selector);
  if (node) node.textContent = text;
}

const input = (selector: string, root?: ParentNode): HTMLInputElement => $<HTMLInputElement>(selector, root);
const select = (selector: string, root?: ParentNode): HTMLSelectElement => $<HTMLSelectElement>(selector, root);
const textarea = (selector: string, root?: ParentNode): HTMLTextAreaElement => $<HTMLTextAreaElement>(selector, root);
const fullName = (c: Partial<Row>): string =>
  `${c.first_name ?? ""} ${c.last_name ?? ""}`.trim() || (c.email ?? "") || "Unnamed";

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

// --- API ---------------------------------------------------------------------

const campaign = (): string => select("#campaign").value;

function errorMessage(data: unknown, fallback: string): string {
  if (typeof data === "object" && data !== null && "error" in data && typeof data.error === "string") return data.error;
  return fallback;
}

/** Calls our own API. Responses are trusted to match T: they come from the Go server in this binary. */
async function api<T>(path: string, body?: object): Promise<T> {
  let res: Response;
  try {
    res = await fetch(
      path,
      body === undefined
        ? {}
        : {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ campaign: campaign(), ...body }),
          },
    );
  } catch {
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
};

const pageSize = (): number => Number(select("#size").value);
const pageCount = (): number => Math.max(1, Math.ceil(state.total / pageSize()));
const currentCampaign = (): Campaign | undefined => state.campaigns.find((c) => c.name === campaign());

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
  fillSelect(
    select("#campaign"),
    state.campaigns.map((c) => new Option(c.name)),
    new Option("One-off messages", ""),
  );
  fillSelect(
    select("#f-event"),
    state.events.map((e) => new Option(`${e.name} (${String(e.count)})`, e.name)),
    new Option("Any", ""),
  );
  $("#event-list").replaceChildren(...state.events.map((e) => new Option(e.name)));
  renderCampaign();
}

let loadToken = 0;
async function loadContacts(): Promise<void> {
  const token = ++loadToken;
  const params = {
    campaign: campaign(),
    q: input("#q").value.trim(),
    event: select("#f-event").value,
    status: select("#f-status").value,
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
  await Promise.all([loadMeta(), loadContacts()]);
};

// --- campaign bar -------------------------------------------------------------

function renderCampaign(): void {
  const c = currentCampaign();
  $("#edit-campaign").hidden = !c;
  $("#draft-all").hidden = !c;
  if (!c) {
    say("#campaign-summary", "Messages to one person at a time. Pick or create a campaign to write to a group.");
    return;
  }
  const who = [c.event && `people from ${c.event}`, c.since && `connected since ${c.since}`].filter(Boolean).join(", ");
  const audience = who ? who.charAt(0).toUpperCase() + who.slice(1) : "Everyone";
  say("#campaign-summary", `${audience}. ${c.brief || "No brief yet."}`);
}

// --- table -------------------------------------------------------------------

function rowCheckbox(c: Row): HTMLTableCellElement {
  const check = el("input", { type: "checkbox", checked: state.selected.has(c.id) });
  check.setAttribute("aria-label", `Select ${fullName(c)}`);
  check.addEventListener("change", () => {
    if (check.checked) state.selected.add(c.id);
    else state.selected.delete(c.id);
    renderBulk();
  });
  return el("td", { className: "check" }, el("label", { className: "hit" }, check));
}

function tableRow(c: Row): HTMLTableRowElement {
  const open = el("button", { type: "button", className: "name-button", textContent: fullName(c) });
  open.addEventListener("click", () => void openContact(c.id, true));
  const tags = c.events.map((e) => el("span", { className: "tag", textContent: e }));
  const row = el(
    "tr",
    {},
    rowCheckbox(c),
    el("th", { scope: "row" }, open, el("small", { textContent: c.title })),
    el("td", { textContent: c.company }),
    el("td", {}, el("span", { className: "tags" }, ...tags)),
    el("td", {}, el("span", { className: `status ${c.status}`, textContent: c.status })),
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
    void openContact(c.id, true);
  });
  return row;
}

function renderTable(): void {
  say("#count", `(${String(state.total)})`);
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
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    void saveContact(form, c);
  });
}

async function saveContact(form: HTMLFormElement, c: Draftable): Promise<void> {
  const fields = formValues(form);
  const saved =
    c.id === undefined
      ? await api<Row>("/api/contacts", { ...fields, events: c.events })
      : await api<Row>(`/api/contacts/${String(c.id)}`, fields);
  await reload();
  renderContact(saved);
  say("#detail-status", saved.created === false ? "Already in your contacts: merged into the existing one." : "Saved.");
}

const sendLabel = (channel: string): string => (channel === "email" ? "Open in Gmail" : "Copy & open LinkedIn");

function wireMessage(view: ParentNode, c: Row): void {
  const channel = select("#d-channel", view);
  channel.value = c.channel || currentCampaign()?.channel || (c.linkedin_url || !c.email ? "linkedin" : "email");
  textarea("#draft", view).value = c.draft;
  say("#msg-title", "");
  $("#msg-title", view).textContent = campaign() ? `Message for ${campaign()}` : "One-off message";
  $("#send-btn", view).textContent = sendLabel(channel.value);
  channel.addEventListener("change", () => {
    $("#send-btn").textContent = sendLabel(channel.value);
  });
  $<HTMLButtonElement>("#draft-btn", view).addEventListener("click", (e) => void draftOne(c, e.currentTarget));
  $("#send-btn", view).addEventListener("click", () => void sendOne(c));
  $("#sent-btn", view).addEventListener("click", () => void markSent(c));
}

async function draftOne(c: Row, button: EventTarget | null): Promise<void> {
  const btn = button instanceof HTMLButtonElement ? button : null;
  if (btn) btn.disabled = true;
  say("#detail-status", "Drafting with your AI tool, this takes about half a minute…");
  try {
    const drafted = await api<Row>(`/api/contacts/${String(c.id)}/draft`, { channel: select("#d-channel").value });
    renderContact(drafted);
    textarea("#draft").focus();
    say("#detail-status", "Draft ready. Read it through before sending.");
    void loadContacts();
  } catch (err) {
    if (btn) btn.disabled = false;
    throw err;
  }
}

async function sendOne(c: Row): Promise<void> {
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
  if (channel === "linkedin") await navigator.clipboard.writeText(draft);
  window.open(saved.send_url, "_blank", "noopener,noreferrer");
  state.current = saved;
  say(
    "#detail-status",
    channel === "linkedin"
      ? "Draft copied. On their profile, click Message, paste and send, then come back and mark it sent."
      : "Opened in Gmail. Send it there, then mark it sent here.",
  );
}

async function markSent(c: Row): Promise<void> {
  renderContact(await api<Row>(`/api/contacts/${String(c.id)}/sent`, {}));
  say("#detail-status", "Marked sent.");
  void loadContacts();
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
    say("#import-dialog .form-error", err instanceof Error ? err.message : String(err));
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
    state.page = 1;
    say("#progress", "");
    renderCampaign();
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
    select("#campaign").value = saved.name;
    select("#campaign").dispatchEvent(new Event("change"));
  } catch (err) {
    say("#campaign-dialog .form-error", err instanceof Error ? err.message : String(err));
  }
}

// --- settings ----------------------------------------------------------------

function setupSettings(): void {
  const dialog = $<HTMLDialogElement>("#settings-dialog");
  const form = $<HTMLFormElement>("#settings-form");
  const preset = select("#s-preset");
  const agent = input("#s-agent");
  $("#open-settings").addEventListener("click", () => void openSettings(dialog, form));
  preset.addEventListener("change", () => {
    if (preset.value) agent.value = preset.value;
  });
  $("#s-test").addEventListener("click", () => void testAgent());
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    void saveSettings(dialog, form);
  });
}

async function openSettings(dialog: HTMLDialogElement, form: HTMLFormElement): Promise<void> {
  const s = await api<Settings>("/api/settings");
  fillForm(form, s);
  const preset = select("#s-preset");
  preset.replaceChildren(
    new Option(`Auto-detect (${s.detected || "none found"})`, ""),
    ...s.presets.map((p) => new Option(`${p.label}: ${p.command}`, p.command)),
  );
  preset.value = s.presets.some((p) => p.command === s.agent) ? s.agent : "";
  say("#settings-dialog .form-error", "");
  say("#s-test-result", "");
  dialog.showModal();
}

async function testAgent(): Promise<void> {
  say("#s-test-result", "Asking your AI tool to reply…");
  try {
    const r = await api<{ reply: string }>("/api/settings/test", { agent: input("#s-agent").value });
    say("#s-test-result", `Works. It replied: ${r.reply}`);
  } catch (err) {
    say("#s-test-result", err instanceof Error ? err.message : String(err));
  }
}

async function saveSettings(dialog: HTMLDialogElement, form: HTMLFormElement): Promise<void> {
  try {
    await api("/api/settings", formValues(form));
    dialog.close();
    say("#progress", "Settings saved.");
  } catch (err) {
    say("#settings-dialog .form-error", err instanceof Error ? err.message : String(err));
  }
}

// --- draft a whole campaign ----------------------------------------------------

async function draftAll(button: HTMLButtonElement): Promise<void> {
  const camp = campaign();
  const { items } = await api<Page>(`/api/contacts?${query({ campaign: camp, status: "new", size: 0 })}`);
  if (!items.length) {
    say("#progress", "Everyone in this campaign already has a draft.");
    return;
  }
  if (!confirm(`Draft ${String(items.length)} messages with your AI tool? About half a minute each, 4 at a time.`))
    return;
  button.disabled = true;
  const queue = items.map((c) => c.id);
  let done = 0;
  let failed = 0;
  const worker = async (): Promise<void> => {
    for (let id = queue.shift(); id !== undefined; id = queue.shift()) {
      try {
        await api(`/api/contacts/${String(id)}/draft`, { campaign: camp });
      } catch {
        failed++;
      }
      done++;
      say(
        "#progress",
        `Drafting: ${String(done)} of ${String(items.length)} done${failed ? `, ${String(failed)} failed` : ""}…`,
      );
    }
  };
  await Promise.all(Array.from({ length: 4 }, worker)); // same as the CLI's 4 workers
  button.disabled = false;
  const failures = failed ? `, ${String(failed)} failed (try those one by one)` : "";
  say("#progress", `Finished: ${String(done - failed)} drafted${failures}. Filter by status "drafted" to review them.`);
  await loadContacts();
}

// --- start -------------------------------------------------------------------

function start(): void {
  setupTheme();
  setupTable();
  setupImport();
  setupCampaigns();
  setupSettings();
  for (const button of document.querySelectorAll("[data-close]")) {
    button.addEventListener("click", () => button.closest("dialog")?.close());
  }
  $("#new-contact").addEventListener("click", () => {
    renderContact({ events: [], status: "new" }, true);
  });
  $<HTMLButtonElement>("#draft-all").addEventListener("click", (e) => {
    if (e.currentTarget instanceof HTMLButtonElement) void draftAll(e.currentTarget);
  });
  // anything that fails without its own handler still tells you why
  addEventListener("unhandledrejection", (e: PromiseRejectionEvent) => {
    say("#progress", e.reason instanceof Error ? e.reason.message : String(e.reason));
  });
  void reload();
}

start();
