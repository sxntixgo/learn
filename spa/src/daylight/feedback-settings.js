// Settings, Feedback: where the Feedback button sends to, the same screen in every app, made with
// plain DOM so React, Svelte and plain pages share it. The app brings `load` and `save`; this file
// is the form. The key is write-only: the server says only whether one is saved.

/* global document, fetch */
// The kit's own icons, icons.ts.
const ICONS = {
  warn: 'M12 4.500l8.500 15h-17zM12 10.500v4M12 17v.1',
  check: 'M5.500 12.500l4 4L18.500 7.500',
};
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

function note(kind, ...text) {
  const icon = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  icon.setAttribute('viewBox', '0 0 24 24');
  icon.setAttribute('class', 'dl-icon');
  icon.setAttribute('aria-hidden', 'true');
  const path = icon.appendChild(document.createElementNS('http://www.w3.org/2000/svg', 'path'));
  path.setAttribute('d', ICONS[kind === 'ok' ? 'check' : 'warn']);
  return el(
    'div',
    {
      class: kind ? `dl-note is-${kind}` : 'dl-note',
      role: kind === 'err' ? 'alert' : kind === 'ok' ? 'status' : undefined,
    },
    kind ? icon : null,
    el('div', { class: 'grow' }, ...text)
  );
}

const messageOf = (e) =>
  e instanceof Error && e.message ? e.message : 'Something went wrong. Try again.';

/** Draws the screen in `root` and returns a function that takes it away. See feedback-settings.d.ts. */
export function feedbackSettingsScreen(root, { load, save, sub = '' }) {
  let gone = false;
  const show = (...nodes) => {
    if (!gone) root.replaceChildren(...nodes);
  };

  async function start() {
    show(el('div', { class: 'dl-card', role: 'status' }, 'Loading…'));
    let view;
    try {
      view = await load();
    } catch (e) {
      const again = el('button', { type: 'button', class: 'dl-btn' }, 'Try again');
      again.addEventListener('click', start);
      const failed = note('err', messageOf(e));
      failed.append(again);
      return show(failed);
    }
    show(form(view));
  }

  function form(view, saved) {
    const locked = !!view.locked;
    const answer = el('div', { class: 'is-full' });
    const say = (...nodes) => answer.replaceChildren(...nodes);

    const onId = `fb-on-${++ids}`;
    const on = el('input', {
      id: onId,
      class: 'dl-switch',
      type: 'checkbox',
      role: 'switch',
      disabled: locked,
    });
    on.checked = view.enabled;

    const urlId = `fb-url-${++ids}`;
    const url = el('input', {
      id: urlId,
      class: 'dl-input',
      inputMode: 'url',
      autocomplete: 'off',
      disabled: locked,
      placeholder: 'https://todo.example.com/api/v1/feedback',
      'aria-describedby': `${urlId}-hint`,
    });
    url.value = view.url || '';
    const keyId = `fb-key-${++ids}`;
    const key = el('input', {
      id: keyId,
      class: 'dl-input',
      type: 'password',
      autocomplete: 'new-password',
      disabled: locked,
      placeholder: view.key_set ? 'Saved' : '',
      'aria-describedby': `${keyId}-hint`,
    });
    const listId = `fb-list-${++ids}`;
    const list = el('input', {
      id: listId,
      class: 'dl-input',
      autocomplete: 'off',
      maxLength: 100,
      disabled: locked,
      placeholder: 'Feedback',
      'aria-describedby': `${listId}-hint`,
    });
    list.value = view.list || '';
    const forgetId = `fb-forget-${++ids}`;
    const forget = view.key_set
      ? el('input', { id: forgetId, class: 'dl-check', type: 'checkbox', disabled: locked })
      : null;

    const submit = el(
      'button',
      { type: 'submit', class: 'dl-btn is-primary', disabled: locked },
      'Save'
    );
    const box = el(
      'form',
      { class: 'dl-card dl-sso', 'aria-label': 'Feedback' },
      el('h2', {}, 'Feedback'),
      sub ? el('p', { class: 'dl-hint is-full' }, sub) : null,
      view.locked ? note('warn', view.locked) : null,
      view.key_unreadable
        ? note(
            'err',
            el('b', {}, 'The API key has to be entered again'),
            "The server's own secret changed since it was saved."
          )
        : null,
      view.source === 'env' && !locked
        ? note(
            '',
            "These values come from the server's environment. What you save here is used instead, from then on."
          )
        : null,
      el(
        'div',
        { class: 'dl-setting is-full' },
        el(
          'label',
          { for: onId },
          'Send feedback',
          el('small', {}, 'Off hides the Feedback button and the server refuses what is sent')
        ),
        on
      ),
      el(
        'div',
        { class: 'dl-field is-full' },
        el('label', { for: urlId }, 'Feedback server'),
        url,
        el(
          'span',
          { class: 'dl-hint', id: `${urlId}-hint` },
          "The todo app's feedback address, ending in /api/v1/feedback."
        )
      ),
      el(
        'div',
        { class: 'dl-field is-full' },
        el('label', { for: keyId }, 'API key'),
        key,
        el(
          'span',
          { class: 'dl-hint', id: `${keyId}-hint` },
          view.key_set
            ? 'Leave empty to keep the saved one.'
            : 'A todo API token with only the feedback scope. Stored encrypted, and never shown again.'
        )
      ),
      el(
        'div',
        { class: 'dl-field is-full' },
        el('label', { for: listId }, 'List'),
        list,
        el(
          'span',
          { class: 'dl-hint', id: `${listId}-hint` },
          'The todo list that receives it, made if missing. Empty: Feedback. A key limited to one list in todo sends there instead.'
        )
      ),
      forget
        ? el(
            'div',
            { class: 'dl-setting is-full' },
            el(
              'label',
              { for: forgetId },
              'Remove the saved key',
              el('small', {}, 'Turn feedback off first')
            ),
            forget
          )
        : null,
      answer,
      el('div', { class: 'dl-actions is-full' }, submit)
    );

    box.addEventListener('submit', (event) => {
      event.preventDefault();
      if (locked || submit.disabled) return;
      const patch = { enabled: on.checked, url: url.value.trim(), list: list.value.trim() };
      if (key.value.trim()) patch.key = key.value.trim();
      else if (forget?.checked) patch.key = '';
      submit.disabled = true;
      url.removeAttribute('aria-invalid');
      say();
      save(patch).then(
        (next) => show(form(next, true)),
        (e) => {
          say(note('err', messageOf(e)));
          submit.disabled = false;
        }
      );
    });
    if (saved)
      say(
        note('ok', view.enabled ? 'Saved. The Feedback button is on.' : 'Saved. Feedback is off.')
      );
    return box;
  }

  void start();
  return () => {
    gone = true;
    root.replaceChildren();
  };
}

/** `load` and `save` for a server that answers {error} on failure; `method` is how it saves (PUT unless said). */
export function feedbackSettingsOverHttp(base, method = 'PUT') {
  const ask = async (m, body) => {
    const res = await fetch(base, {
      method: m,
      cache: 'no-store',
      headers: body ? { 'Content-Type': 'application/json' } : {},
      body: body && JSON.stringify(body),
    });
    const said = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(said.error || said.reason || `The server answered ${res.status}.`);
    return said;
  };
  return { load: () => ask('GET'), save: (patch) => ask(method, patch) };
}
