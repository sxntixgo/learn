// Settings, Activity: who signed in, from where, and what changed — the same screen in every app,
// made with plain DOM so React, Svelte and plain pages share it. The app brings the requests
// (gokit's audit.ListHandler answers them); this file is the screen. The phone apps draw their own
// rows with the words below (describe, whoOf, whereOf, timeOf, dayLabel), and touch no DOM.

/* global document, fetch, URLSearchParams */

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(props)) {
    if (value === undefined || value === false) continue;
    if (name in node && typeof value !== 'string') node[name] = value;
    else node.setAttribute(name, value);
  }
  node.append(...children.filter((c) => c !== null && c !== undefined && c !== ''));
  return node;
}

const messageOf = (e) =>
  e instanceof Error && e.message ? e.message : 'Something went wrong. Try again.';

/** What the filter offers, and the event types each choice asks the server for. */
export const ACTIVITY_KINDS = [
  { id: 'all', label: 'Everything', types: [] },
  { id: 'signins', label: 'Sign-ins', types: ['signin.ok', 'signin.failed'] },
  { id: 'failed', label: 'Failed sign-ins', types: ['signin.failed'] },
  { id: 'changes', label: 'Changes', types: ['activity'] },
  {
    id: 'sessions',
    label: 'Sessions',
    types: ['signout', 'signout.all', 'session.start', 'session.rotate', 'session.expired'],
  },
];

const VERBS = { POST: 'Created or ran', PUT: 'Changed', PATCH: 'Changed', DELETE: 'Deleted' };
const METHODS = {
  oidc: 'with single sign-on',
  password: 'with a password',
  bearer: 'on the phone',
  cookie: 'in the browser',
  api_token: 'with an API token',
};
const words = (code) => code.replaceAll(/[._]/g, ' ');

/** One event in plain words: { what, more, failed }. Exported for the apps' tests. */
export function describe(e) {
  switch (e.type) {
    case 'signin.ok':
      return { what: `Signed in ${METHODS[e.method] ?? ''}`.trim(), more: '' };
    case 'signin.failed':
      return { what: 'Sign-in failed', more: e.reason ? words(e.reason) : '', failed: true }; // the row names who, from e.login
    case 'signout':
      return { what: 'Signed out', more: '' };
    case 'signout.all':
      return { what: 'Signed out everywhere', more: '' };
    case 'session.start':
      return { what: `Session started ${METHODS[e.method] ?? ''}`.trim(), more: '' };
    case 'session.rotate':
      return { what: 'Session renewed', more: '' };
    case 'session.expired':
      return { what: 'Session ended', more: e.reason ? words(e.reason) : '' };
  }
  const failed = e.status >= 400;
  if (e.action?.startsWith('http.') && e.route) {
    // gokit's middleware writes "POST /api/x"; a route without its method takes it from the action.
    const [method, path] = e.route.includes(' ')
      ? e.route.split(' ')
      : [e.action.slice(5).toUpperCase(), e.route];
    const thing = path.replace(/^\/api(\/v\d+)?\//, '');
    const what = `${failed ? 'Tried: ' : ''}${VERBS[method] ?? method} ${thing}`;
    return {
      what,
      more: [e.target, failed ? `refused (${e.status})` : ''].filter(Boolean).join(' · '),
      failed,
    };
  }
  const what = e.action ? words(e.action) : words(e.type);
  const detail = Object.entries(e.detail ?? {}).map(([k, v]) => `${words(k)}: ${v}`);
  return {
    what: what[0].toUpperCase() + what.slice(1),
    more: [e.target, ...detail].filter(Boolean).join(' · '),
    failed,
  };
}

/** A key that is the same for two times on the same local day. */
export const dayOf = (t) => new Date(t).toDateString();
/** "Today", "Yesterday", or the date: the heading over each day's rows. */
export function dayLabel(t) {
  const day = new Date(t);
  const today = new Date();
  const yesterday = new Date(today);
  yesterday.setDate(today.getDate() - 1);
  if (day.toDateString() === today.toDateString()) return 'Today';
  if (day.toDateString() === yesterday.toDateString()) return 'Yesterday';
  return day.toLocaleDateString(undefined, {
    weekday: 'long',
    day: 'numeric',
    month: 'long',
    year: day.getFullYear() === today.getFullYear() ? undefined : 'numeric',
  });
}

/** A short browser name for the row: enough to tell a phone from a laptop. */
export function deviceOf(ua = '') {
  if (!ua) return '';
  const os = /iPhone|iPad/.test(ua)
    ? ua.includes('iPad')
      ? 'iPad'
      : 'iPhone'
    : /Android/.test(ua)
      ? 'Android'
      : /Mac OS X/.test(ua)
        ? 'Mac'
        : /Windows/.test(ua)
          ? 'Windows'
          : /Linux/.test(ua)
            ? 'Linux'
            : '';
  const app = /Edg\//.test(ua)
    ? 'Edge'
    : /Firefox\//.test(ua)
      ? 'Firefox'
      : /Chrome\//.test(ua)
        ? 'Chrome'
        : /Safari\//.test(ua)
          ? 'Safari'
          : /curl\//.test(ua)
            ? 'curl'
            : '';
  return [app, os].filter(Boolean).join(' on ') || ua.slice(0, 40);
}

/** Who the row is about: their name, the login somebody tried, or why there is neither. */
export const whoOf = (e) =>
  e.user_name || e.login || (e.user_id ? 'A deleted account' : 'Not signed in');
/** Where from: the address and the device. */
export const whereOf = (e) => [e.ip, deviceOf(e.user_agent)].filter(Boolean).join(' · ');
/** The row's time of day, in the reader's own clock. */
export const timeOf = (e) =>
  new Date(e.time).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });

/**
 * Draws the screen in `root` and returns a function that takes it away. See activity.d.ts.
 */
export function activityScreen(root, { load, people, pageSize = 50 }) {
  let gone = false;
  let kind = 'all';
  let person = '';
  let events = [];
  let until;
  let more = false;
  let busy = false;
  const list = el('div', { class: 'dl-activity-list' });
  const foot = el('div', { class: 'dl-activity-foot' });

  const kindSelect = el(
    'select',
    { class: 'dl-select', 'aria-label': 'What to show' },
    ...ACTIVITY_KINDS.map((k) => el('option', { value: k.id }, k.label))
  );
  kindSelect.addEventListener('change', () => {
    kind = kindSelect.value;
    void reload();
  });
  const personSelect = el(
    'select',
    { class: 'dl-select', 'aria-label': 'Whose activity', hidden: true },
    el('option', { value: '' }, 'Everyone')
  );
  personSelect.addEventListener('change', () => {
    person = personSelect.value;
    void reload();
  });

  root.replaceChildren(
    el(
      'section',
      { class: 'dl-card dl-activity', 'aria-label': 'Activity' },
      el(
        'div',
        { class: 'dl-activity-head' },
        el('h2', {}, 'Activity'),
        el('span', { class: 'dl-actions' }, personSelect, kindSelect)
      ),
      el(
        'p',
        { class: 'dl-activity-about' },
        'Sign-ins, sessions and every change, newest first. Kept for 180 days.'
      ),
      list,
      foot
    )
  );

  if (people) {
    people().then(
      (all) => {
        if (gone || all.length === 0) return;
        personSelect.append(...all.map((p) => el('option', { value: p.id }, p.name)));
        personSelect.hidden = false;
      },
      () => {}
    ); // without names the filter stays hidden; the list still works
  }

  async function fetchPage(offset) {
    const types = ACTIVITY_KINDS.find((k) => k.id === kind).types;
    return load({
      user: person || undefined,
      types,
      until: offset > 0 ? until : undefined,
      limit: pageSize,
      offset,
    });
  }

  async function reload() {
    busy = true;
    list.replaceChildren(el('div', { role: 'status', class: 'dl-activity-empty' }, 'Loading…'));
    foot.replaceChildren();
    try {
      const page = await fetchPage(0);
      if (gone) return;
      ({ events, until, more } = page);
      draw();
    } catch (e) {
      if (gone) return;
      const again = el('button', { type: 'button', class: 'dl-btn' }, 'Try again');
      again.addEventListener('click', reload);
      list.replaceChildren(
        el(
          'div',
          { class: 'dl-note is-err', role: 'alert' },
          el('div', { class: 'grow' }, messageOf(e)),
          again
        )
      );
    } finally {
      busy = false;
    }
  }

  async function older(button) {
    if (busy) return;
    busy = true;
    button.disabled = true;
    try {
      const page = await fetchPage(events.length);
      if (gone) return;
      events = events.concat(page.events);
      more = page.more;
      draw();
    } catch (e) {
      if (gone) return;
      button.disabled = false;
      foot.prepend(
        el(
          'div',
          { class: 'dl-note is-err', role: 'alert' },
          el('div', { class: 'grow' }, messageOf(e))
        )
      );
    } finally {
      busy = false;
    }
  }

  function row(e) {
    const { what, more: extra, failed } = describe(e);
    const who = whoOf(e);
    const where = whereOf(e);
    const time = timeOf(e);
    return el(
      'div',
      { class: `dl-row dl-activity-row${failed ? ' is-failed' : ''}` },
      el('time', { datetime: e.time, title: new Date(e.time).toLocaleString() }, time),
      el(
        'span',
        { class: 'grow' },
        el('b', {}, what),
        el('small', {}, [who, extra].filter(Boolean).join(' · ')),
        where ? el('small', {}, where) : null
      ),
      failed ? el('span', { class: 'dl-tag is-failed' }, 'Failed') : null
    );
  }

  function draw() {
    if (events.length === 0) {
      list.replaceChildren(
        el(
          'div',
          { class: 'dl-activity-empty' },
          kind === 'all' && !person ? 'Nothing yet.' : 'Nothing matches.'
        )
      );
    } else {
      const out = [];
      let day = '';
      for (const e of events) {
        if (dayOf(e.time) !== day) {
          day = dayOf(e.time);
          out.push(el('h3', { class: 'dl-activity-day' }, dayLabel(e.time)));
        }
        out.push(row(e));
      }
      list.replaceChildren(...out);
    }
    foot.replaceChildren();
    if (more) {
      const b = el('button', { type: 'button', class: 'dl-btn' }, 'Show older');
      b.addEventListener('click', () => older(b));
      foot.append(b);
    }
  }

  void reload();
  return () => {
    gone = true;
    root.replaceChildren();
  };
}

/** The request for a server that mounts gokit's audit.ListHandler at `url`. `headers` adds, for example, a CSRF token. */
export function activityOverHttp(url, headers = () => ({})) {
  return {
    load: async ({ user, types = [], until, limit, offset } = {}) => {
      const q = new URLSearchParams();
      if (user) q.set('user', user);
      if (types.length > 0) q.set('type', types.join(','));
      if (until) q.set('until', until);
      if (limit) q.set('limit', String(limit));
      if (offset) q.set('offset', String(offset));
      const res = await fetch(`${url}?${q}`, { cache: 'no-store', headers: headers() });
      const said = await res.json().catch(() => ({}));
      if (!res.ok)
        throw new Error(
          sentence(said.error ? words(said.error) : `the server answered ${res.status}`)
        );
      return said;
    },
  };
}

const sentence = (text) => `${text[0].toUpperCase()}${text.slice(1)}.`;
