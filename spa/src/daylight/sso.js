// Settings, Single sign-on: the same screen in every app, made with plain DOM so React, Svelte and
// plain pages share it. The app brings `load`, `save` and `test`; this file is the form.

/* global document, navigator, fetch */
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

/**
 * Draws the screen in `root` and returns a function that takes it away. See sso.d.ts for the options.
 */
export function ssoScreen(
  root,
  {
    load,
    save,
    test,
    required = false,
    button = true,
    sub = '',
    passwords = 'Passwords keep working',
  }
) {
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
    const inputs = {};

    const field = (name, label, props, hint, wide) => {
      const id = `sso-${name}-${++ids}`;
      const input = el('input', {
        id,
        class: 'dl-input',
        autocomplete: 'off',
        disabled: locked,
        'aria-describedby': hint ? `${id}-hint` : undefined,
        ...props,
      });
      inputs[name] = input;
      return el(
        'div',
        { class: wide ? 'dl-field is-full' : 'dl-field' },
        el('label', { for: id }, label),
        input,
        hint ? el('span', { class: 'dl-hint', id: `${id}-hint` }, hint) : null
      );
    };

    const onId = `sso-on-${++ids}`;
    const on = el('input', {
      id: onId,
      class: 'dl-switch',
      type: 'checkbox',
      role: 'switch',
      disabled: locked,
    });
    on.checked = view.enabled;

    const copy = el(
      'button',
      { type: 'button', class: 'dl-btn', disabled: !view.redirect_url },
      'Copy'
    );
    const redirect = field(
      'redirect_url',
      'Redirect URI',
      { readOnly: true, disabled: false },
      'Enter this exact address at your provider.',
      true
    );
    inputs.redirect_url.value = view.redirect_url || '';
    inputs.redirect_url.addEventListener('focus', () => inputs.redirect_url.select());
    const line = el('div', { class: 'dl-ssocopy' });
    inputs.redirect_url.replaceWith(line);
    line.append(inputs.redirect_url, copy);
    copy.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(view.redirect_url);
        say(note('ok', 'Address copied.'));
      } catch {
        inputs.redirect_url.select(); // no permission, or an insecure origin
      }
    });

    const fields = [
      field(
        'issuer',
        'Issuer URL',
        { inputMode: 'url', placeholder: 'https://idp.example.com/realms/main' },
        'The address of your identity provider.',
        true
      ),
      field('client_id', 'Client ID'),
      field(
        'client_secret',
        'Client secret',
        {
          type: 'password',
          autocomplete: 'new-password',
          placeholder: view.has_secret ? 'Saved' : '',
        },
        view.has_secret
          ? 'Leave empty to keep the saved one.'
          : 'Stored encrypted, and never shown again.'
      ),
      button
        ? field(
            'button_label',
            'Button label',
            { maxLength: 60, placeholder: 'SSO' },
            'What the button on the sign-in page says.'
          )
        : null,
    ];
    inputs.issuer.value = view.issuer || '';
    inputs.client_id.value = view.client_id || '';
    if (button) inputs.button_label.value = view.button_label || '';

    const submit = el(
      'button',
      { type: 'submit', class: 'dl-btn is-primary', disabled: locked },
      'Save'
    );
    const check = el(
      'button',
      { type: 'button', class: 'dl-btn', disabled: locked },
      'Test connection'
    );
    const busy = async (work) => {
      submit.disabled = check.disabled = true;
      for (const input of Object.values(inputs)) input.removeAttribute('aria-invalid');
      say();
      try {
        await work();
      } catch (e) {
        inputs[e?.field]?.setAttribute('aria-invalid', 'true');
        say(note('err', messageOf(e)));
      } finally {
        submit.disabled = check.disabled = locked;
      }
    };
    check.addEventListener('click', () =>
      busy(async () => {
        const endpoint = await test(inputs.issuer.value.trim());
        say(note('ok', `The provider answered. People sign in at ${endpoint}`));
      })
    );

    const box = el(
      'form',
      { class: 'dl-card dl-sso', 'aria-label': 'Single sign-on' },
      el('h2', {}, 'Single sign-on'),
      sub ? el('p', { class: 'dl-hint is-full' }, sub) : null,
      view.locked ? note('warn', view.locked) : null,
      view.secret_unreadable
        ? note(
            'err',
            el('b', {}, 'The client secret has to be entered again'),
            "The server's own secret changed since it was saved."
          )
        : null,
      view.source === 'env' && !locked
        ? note(
            '',
            "These values come from the server's environment. What you save here is used instead, from then on."
          )
        : null,
      required
        ? note(
            '',
            'This is the only way to sign in. After a change, keep this page open until a sign-in works in another browser.'
          )
        : el(
            'div',
            { class: 'dl-setting is-full' },
            el(
              'label',
              { for: onId },
              'Offer single sign-on on the sign-in page',
              el('small', {}, passwords)
            ),
            on
          ),
      ...fields,
      redirect,
      answer,
      el('div', { class: 'dl-actions is-full' }, check, submit)
    );

    box.addEventListener('submit', (event) => {
      event.preventDefault();
      if (locked || submit.disabled) return;
      const patch = {
        issuer: inputs.issuer.value.trim(),
        client_id: inputs.client_id.value.trim(),
      };
      if (!required) patch.enabled = on.checked;
      if (button) patch.button_label = inputs.button_label.value.trim();
      if (inputs.client_secret.value) patch.client_secret = inputs.client_secret.value; // empty keeps the saved one
      void busy(async () => {
        show(form(await save(patch), true));
      });
    });
    if (saved)
      say(
        note(
          'ok',
          required
            ? 'Saved.'
            : view.enabled
              ? 'Saved. Single sign-on is on the sign-in page.'
              : 'Saved. Single sign-on is off.'
        )
      );
    return box;
  }

  void start();
  return () => {
    gone = true;
    root.replaceChildren();
  };
}

const messageOf = (e) =>
  e instanceof Error && e.message ? e.message : 'Something went wrong. Try again.';

/** `load`, `save` and `test` for a server that answers 400 {field, reason} or {error}, as most apps here do. */
export function ssoOverHttp(base) {
  const ask = async (method, path, body) => {
    const res = await fetch(base + path, {
      method,
      cache: 'no-store',
      headers: body ? { 'Content-Type': 'application/json' } : {},
      body: body && JSON.stringify(body),
    });
    const said = await res.json().catch(() => ({}));
    if (!res.ok)
      throw Object.assign(
        new Error(said.reason || said.error || `The server answered ${res.status}.`),
        { field: said.field }
      );
    return said;
  };
  return {
    load: () => ask('GET', ''),
    save: (patch) => ask('PUT', '', patch),
    test: async (issuer) => (await ask('POST', '/test', { issuer })).authorization_endpoint,
  };
}
