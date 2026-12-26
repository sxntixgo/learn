// Settings, Users: the same screen in every app, made with plain DOM so React, Svelte and plain
// pages share it. The app brings the requests; this file is the screen.

/* global document, fetch */
let ids = 0;

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(props)) {
    if (value === undefined || value === false) continue;
    if (name in node && typeof value !== 'string') node[name] = value;
    else node.setAttribute(name, value);
  }
  node.append(...children.filter((c) => c !== null && c !== undefined));
  return node;
}

const nameOf = (a) => a.name || a.login;
const messageOf = (e) =>
  e instanceof Error && e.message ? e.message : 'Something went wrong. Try again.';

/**
 * Draws the screen in `root` and returns a function that takes it away. See accounts.d.ts for the options.
 */
export function accountsScreen(
  root,
  { load, open, change, remove, password, loses = 'Everything in it goes too.' }
) {
  let gone = false;
  let view;
  let asking = {}; // the account whose row asks "Delete …?" or "Give … a new password?"
  const say = el('div', { class: 'dl-accounts-say', role: 'status' });
  const body = el('div', { class: 'dl-accounts' });

  function tell(text, failed) {
    say.replaceChildren(
      text
        ? el(
            'div',
            { class: failed ? 'dl-note is-err' : 'dl-note is-ok' },
            el('div', { class: 'grow' }, text)
          )
        : ''
    );
  }

  async function start() {
    root.replaceChildren(el('div', { class: 'dl-card', role: 'status' }, 'Loading…'));
    try {
      view = await load();
    } catch (e) {
      if (gone) return;
      const again = el('button', { type: 'button', class: 'dl-btn' }, 'Try again');
      again.addEventListener('click', start);
      root.replaceChildren(
        el(
          'div',
          { class: 'dl-note is-err', role: 'alert' },
          el('div', { class: 'grow' }, messageOf(e)),
          again
        )
      );
      return;
    }
    if (gone) return;
    root.replaceChildren(say, body);
    draw();
  }

  /** Runs a change, then shows the list as the server has it now. `done` may be made from what the change answered. */
  async function attempt(work, done) {
    tell('');
    for (const control of body.querySelectorAll('button, select, input')) control.disabled = true;
    let failure;
    let answer;
    try {
      answer = await work();
    } catch (e) {
      failure = messageOf(e);
    }
    try {
      view = await load();
    } catch (e) {
      failure ??= messageOf(e);
    }
    if (gone) return;
    asking = {};
    draw();
    tell(failure ?? (typeof done === 'function' ? done(answer) : done), failure !== undefined);
  }

  function button(text, onClick, kind = '') {
    const b = el('button', { type: 'button', class: `dl-btn ${kind}`.trim() }, text);
    b.addEventListener('click', onClick);
    return b;
  }

  function draw(focus) {
    const waiting = view.accounts.filter((a) => a.status === 'waiting');
    body.replaceChildren(
      ...[waiting.length > 0 ? waitingCard(waiting) : null, usersCard(), registrationCard()].filter(
        Boolean
      )
    );
    if (focus) body.querySelector(focus)?.focus();
  }

  const waitingCard = (waiting) =>
    el(
      'section',
      { class: 'dl-card', 'aria-label': 'Waiting for you' },
      el('h2', {}, 'Waiting for you'),
      ...waiting.map((a) =>
        el(
          'div',
          { class: 'dl-row dl-account' },
          el(
            'span',
            { class: 'grow' },
            el('b', {}, nameOf(a)),
            el(
              'small',
              {},
              [
                a.name && a.name !== a.login ? a.login : null,
                `Asked on ${new Date(a.created_at).toLocaleDateString(undefined, { dateStyle: 'medium' })}`,
              ]
                .filter(Boolean)
                .join(' · ')
            )
          ),
          el(
            'span',
            { class: 'dl-actions' },
            labelled(
              button('Refuse', () => attempt(() => remove(a.id), `${nameOf(a)} was refused.`)),
              `Refuse ${nameOf(a)}`
            ),
            labelled(
              button(
                'Accept',
                () =>
                  attempt(
                    () => change(a.id, { status: 'active' }),
                    `${nameOf(a)} can sign in now.`
                  ),
                'is-primary'
              ),
              `Accept ${nameOf(a)}`
            )
          )
        )
      )
    );

  function labelled(node, label) {
    node.setAttribute('aria-label', label);
    return node;
  }

  const usersCard = () =>
    el(
      'section',
      { class: 'dl-card', 'aria-label': 'Users' },
      el('h2', {}, 'Users'),
      ...view.accounts
        .filter((a) => a.status !== 'waiting')
        .map((a) =>
          a.id !== asking.id ? userRow(a) : asking.what === 'password' ? passwordRow(a) : askRow(a)
        )
    );

  function userRow(a) {
    const me = a.id === view.me;
    const about = [
      me ? 'That is you' : null,
      a.name && a.name !== a.login ? a.login : null,
      a.status === 'off' ? 'Turned off' : null,
      a.sso ? 'Single sign-on' : null,
    ]
      .filter(Boolean)
      .join(' · ');
    const who = el(
      'span',
      { class: 'grow' },
      el('b', {}, nameOf(a)),
      about ? el('small', {}, about) : null
    );
    if (me)
      return el(
        'div',
        { class: 'dl-row dl-account' },
        who,
        el('span', { class: 'dl-tag' }, a.role === 'admin' ? 'Admin' : 'User')
      );
    const role = el(
      'select',
      { class: 'dl-select', 'aria-label': `Role of ${nameOf(a)}` },
      el('option', { value: 'user' }, 'User'),
      el('option', { value: 'admin' }, 'Admin')
    );
    role.value = a.role;
    role.addEventListener('change', () => {
      const to = role.value;
      attempt(
        () => change(a.id, { role: to }),
        `${nameOf(a)} is ${to === 'admin' ? 'an admin' : 'a user'} now.`
      );
    });
    const turn =
      a.status === 'off'
        ? labelled(
            button('Turn on', () =>
              attempt(() => change(a.id, { status: 'active' }), `${nameOf(a)} can sign in again.`)
            ),
            `Turn on ${nameOf(a)}`
          )
        : labelled(
            button('Turn off', () =>
              attempt(
                () => change(a.id, { status: 'off' }),
                `${nameOf(a)} was signed out and can't sign in.`
              )
            ),
            `Turn off ${nameOf(a)}`
          );
    return el(
      'div',
      { class: 'dl-row dl-account' },
      who,
      el(
        'span',
        { class: 'dl-actions' },
        a.sso
          ? el(
              'span',
              { class: 'dl-tag', title: "The identity provider's groups set the role" },
              a.role === 'admin' ? 'Admin' : 'User'
            )
          : role,
        password && !a.sso
          ? labelled(
              button('New password', () => ask(a, 'password')),
              `New password for ${nameOf(a)}`
            )
          : null,
        turn,
        labelled(
          button('Delete', () => ask(a, 'delete')),
          `Delete ${nameOf(a)}`
        )
      )
    );
  }

  function ask(a, what) {
    asking = { id: a.id, what };
    tell('');
    draw('[data-keep]');
  }

  function keepButton(text) {
    const keep = button(text, () => {
      asking = {};
      draw();
    });
    keep.setAttribute('data-keep', '');
    return keep;
  }

  const passwordRow = (a) =>
    el(
      'div',
      {
        class: 'dl-row dl-account',
        role: 'group',
        'aria-label': `Give ${nameOf(a)} a new password?`,
      },
      el(
        'span',
        { class: 'grow' },
        el('b', {}, `Give ${nameOf(a)} a new password?`),
        el(
          'small',
          {},
          'The old one stops working. You get one to pass on, and they change it when they sign in.'
        )
      ),
      el(
        'span',
        { class: 'dl-actions' },
        keepButton('Keep the old one'),
        button(
          'Make a new password',
          () =>
            attempt(
              () => password(a.id),
              (made) =>
                el(
                  'span',
                  {},
                  el('b', {}, `The new password of ${nameOf(a)}: `, el('code', {}, made)),
                  ' Copy it now, it is not shown again.'
                )
            ),
          'is-primary'
        )
      )
    );

  function askRow(a) {
    const keep = keepButton('Keep');
    const back = a.sso
      ? ' They can sign in again, with a new account, until the identity provider takes them out of the group.'
      : '';
    return el(
      'div',
      { class: 'dl-row dl-account', role: 'group', 'aria-label': `Delete ${nameOf(a)}?` },
      el(
        'span',
        { class: 'grow' },
        el('b', {}, `Delete ${nameOf(a)}?`),
        el('small', {}, `${loses} This can't be undone.${back}`)
      ),
      el(
        'span',
        { class: 'dl-actions' },
        keep,
        button(
          'Delete account',
          () => attempt(() => remove(a.id), `${nameOf(a)} was deleted.`),
          'is-danger'
        )
      )
    );
  }

  function registrationCard() {
    const id = `accounts-open-${++ids}`;
    const sw = el('input', {
      id,
      class: 'dl-switch',
      type: 'checkbox',
      role: 'switch',
      disabled: view.sso,
    });
    sw.checked = view.open && !view.sso;
    sw.addEventListener('change', () => {
      const to = sw.checked;
      attempt(() => open(to), to ? 'People can register now.' : 'Nobody can register now.');
    });
    return el(
      'section',
      { class: 'dl-card', 'aria-label': 'Registration' },
      el('h2', {}, 'Registration'),
      el(
        'div',
        { class: 'dl-setting' },
        el(
          'label',
          { for: id },
          'People can create an account',
          el(
            'small',
            {},
            view.sso
              ? 'Off while single sign-on is on: its groups decide who gets in'
              : 'They wait until an admin accepts them'
          )
        ),
        sw
      )
    );
  }

  void start();
  return () => {
    gone = true;
    root.replaceChildren();
  };
}

/** The requests for a server that uses gokit's accounts.Handler at `base`. `headers` adds, for example, a CSRF token. */
export function accountsOverHttp(base, headers = () => ({})) {
  const ask = async (method, path, body) => {
    const res = await fetch(base + path, {
      method,
      cache: 'no-store',
      body: body && JSON.stringify(body),
      headers: { ...headers(), ...(body ? { 'Content-Type': 'application/json' } : {}) },
    });
    const said = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(sentence(said.error || `the server answered ${res.status}`));
    return said;
  };
  return {
    load: () => ask('GET', ''),
    open: (to) => ask('PUT', '/registration', { open: to }),
    change: (id, what) => ask('PATCH', `/${encodeURIComponent(id)}`, what),
    remove: (id) => ask('DELETE', `/${encodeURIComponent(id)}`),
  };
}

const sentence = (text) => `${text[0].toUpperCase()}${text.slice(1)}.`;
