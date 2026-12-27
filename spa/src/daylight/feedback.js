// The Feedback button's dialog, the same in every app: what the person writes, and up to three
// screenshots (pick, paste or drop), go to the app's own server (gokit feedback.Handler), which
// passes them to the todo app. Plain DOM in a native <dialog>, so React, Svelte and plain pages
// share it; the app decides where its button goes and only shows it when enabled() says so.

/* global document, fetch, FormData, URL, location */

export const FEEDBACK_LIMITS = {
  pictures: 3,
  bytes: 5 * 1024 * 1024,
  message: 5000,
  types: ['image/png', 'image/jpeg'],
};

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

/** Why a picture can't go along, or "" when it can. */
export function pictureProblem(file, count) {
  if (count >= FEEDBACK_LIMITS.pictures) return 'Add at most 3 pictures.';
  if (!FEEDBACK_LIMITS.types.includes(file.type)) return 'Pictures must be PNG or JPEG.';
  if (file.size > FEEDBACK_LIMITS.bytes) return 'A picture may be at most 5 MB.';
  return '';
}

/**
 * The requests, against the app's feedback.Handler at url. headers (an object, or a function
 * read at each request, for a CSRF cookie) carries what the app's same-origin check wants.
 * send rejects with the server's sentence.
 */
export function feedbackOverHttp(url, { headers = {} } = {}) {
  const ask = async (init) => {
    const extra = typeof headers === 'function' ? headers() : headers;
    const res = await fetch(url, {
      credentials: 'same-origin',
      ...init,
      headers: { ...extra, ...(init?.headers ?? {}) },
    });
    const body = await res.json().catch(() => ({}));
    if (!res.ok)
      throw new Error(body.error || 'Feedback could not be sent right now. Try again later.');
    return body;
  };
  return {
    enabled: () =>
      ask({ method: 'GET' }).then(
        (b) => b.enabled === true,
        () => false
      ),
    send: ({ message, page, pictures }) => {
      const form = new FormData();
      form.append('message', message);
      form.append('page', page);
      for (const p of pictures) form.append('pictures', p, p.name || 'picture');
      return ask({ method: 'POST', body: form });
    },
  };
}

/**
 * Opens the dialog. send gets { message, page, pictures: File[] } and resolves when the server
 * took it. Resolves to true when something was sent, false when the person closed it.
 */
export function openFeedback({ send, page = location.pathname + location.search }) {
  const pictures = [];
  const urls = new Map();
  const text = el('textarea', {
    class: 'dl-input',
    id: 'dl-feedback-text',
    maxLength: FEEDBACK_LIMITS.message,
    rows: 5,
    placeholder: 'What went wrong, or what would you like?',
  });
  const pick = el('input', {
    type: 'file',
    accept: FEEDBACK_LIMITS.types.join(','),
    multiple: true,
    hidden: true,
  });
  const addBtn = el('button', { type: 'button', class: 'dl-btn' }, 'Add a picture');
  const thumbs = el('ul', { class: 'dl-feedback-pics', 'aria-label': 'Pictures' });
  const problem = el('div', { class: 'dl-note is-err', role: 'alert', hidden: true });
  const cancel = el('button', { type: 'button', class: 'dl-btn is-quiet' }, 'Cancel');
  const submit = el('button', { type: 'submit', class: 'dl-btn is-primary' }, 'Send');
  const form = el(
    'form',
    { method: 'dialog', class: 'dl-feedback-form' },
    el('h2', {}, 'Send feedback'),
    el(
      'p',
      {},
      "It goes to the person who runs this app, with the page you're on. Screenshots help."
    ),
    el('label', { class: 'dl-field', for: 'dl-feedback-text' }, 'Your feedback'),
    text,
    el(
      'div',
      { class: 'dl-feedback-add' },
      addBtn,
      el('small', { class: 'dl-muted' }, 'Or paste or drop up to 3 (PNG or JPEG, 5 MB each).'),
      pick
    ),
    thumbs,
    problem,
    el('div', { class: 'dl-actions' }, cancel, submit)
  );
  const dialog = el(
    'dialog',
    { class: 'dl-dialog dl-feedback', 'aria-label': 'Send feedback' },
    form
  );

  const say = (msg) => {
    problem.textContent = msg;
    problem.hidden = !msg;
  };
  const draw = () => {
    thumbs.replaceChildren(
      ...pictures.map((file, i) => {
        if (!urls.has(file)) urls.set(file, URL.createObjectURL(file));
        const remove = el(
          'button',
          { type: 'button', class: 'dl-iconbtn', 'aria-label': `Remove ${file.name || 'picture'}` },
          '×'
        );
        remove.addEventListener('click', () => {
          pictures.splice(i, 1);
          say('');
          draw();
        });
        return el(
          'li',
          {},
          el('img', { src: urls.get(file), alt: file.name || 'picture' }),
          remove
        );
      })
    );
    addBtn.disabled = pictures.length >= FEEDBACK_LIMITS.pictures;
  };
  const add = (files) => {
    for (const f of files) {
      const why = pictureProblem(f, pictures.length);
      if (why) {
        say(why);
        break;
      }
      pictures.push(f);
      say('');
    }
    draw();
  };

  addBtn.addEventListener('click', () => pick.click());
  pick.addEventListener('change', () => {
    add([...pick.files]);
    pick.value = '';
  });
  dialog.addEventListener('paste', (e) => {
    const files = [...(e.clipboardData?.files ?? [])];
    if (files.length) {
      e.preventDefault();
      add(files);
    }
  });
  dialog.addEventListener('dragover', (e) => e.preventDefault());
  dialog.addEventListener('drop', (e) => {
    e.preventDefault();
    add([...(e.dataTransfer?.files ?? [])]);
  });

  return new Promise((resolve) => {
    let sent = false;
    const close = () => dialog.close();
    cancel.addEventListener('click', close);
    dialog.addEventListener('close', () => {
      for (const u of urls.values()) URL.revokeObjectURL(u);
      dialog.remove();
      resolve(sent);
    });
    form.addEventListener('submit', async (e) => {
      e.preventDefault();
      const message = text.value.trim();
      if (!message) {
        say("Write what you'd like to say.");
        text.focus();
        return;
      }
      submit.disabled = true;
      submit.textContent = 'Sending…';
      say('');
      try {
        await send({ message, page, pictures: [...pictures] });
        sent = true;
        form.replaceChildren(
          el('h2', {}, 'Thank you'),
          el('p', { role: 'status' }, 'Your feedback was sent.'),
          el(
            'div',
            { class: 'dl-actions' },
            Object.assign(el('button', { type: 'button', class: 'dl-btn is-primary' }, 'Done'), {
              onclick: close,
            })
          )
        );
        form.querySelector('button')?.focus();
      } catch (err) {
        say(
          err instanceof Error && err.message
            ? err.message
            : 'Feedback could not be sent right now. Try again later.'
        );
        submit.disabled = false;
        submit.textContent = 'Send';
      }
    });
    document.body.append(dialog);
    draw();
    dialog.showModal();
    text.focus();
  });
}
