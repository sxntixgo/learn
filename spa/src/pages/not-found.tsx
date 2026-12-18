/*
 * The 404 screen. web never shipped a custom one and let Next's built-in
 * handle unknown paths; an SPA has no server-rendered equivalent, so this
 * reproduces that page's text rather than inventing a new voice. It renders
 * INSIDE the shell (router root route child), same as every other screen —
 * only the content area changes.
 */
export default function NotFoundPage() {
  return (
    <div style={{ padding: '2rem' }}>
      <h1 style={{ fontSize: '2rem', fontWeight: 600, display: 'inline-block' }}>404</h1>
      <p style={{ display: 'inline-block', marginInlineStart: '0.5rem' }}>This page could not be found.</p>
    </div>
  );
}
