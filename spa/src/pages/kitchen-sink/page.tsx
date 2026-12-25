import css from '../../daylight/theme.css?raw';

/**
 * Every design token of the light theme, read out of theme.css itself, so a
 * new token cannot be missing here. For whoever checks the palette.
 */
const root = css.slice(css.indexOf(':root'), css.indexOf('}'));
const TOKENS = [
  ...root.replace(/\/\*[\s\S]*?\*\//g, '').matchAll(/(--[a-z][a-z0-9-]*)\s*:\s*([^;]+);/g),
].map((match) => ({
  name: match[1]!,
  value: match[2]!.trim(),
}));

const isColor = (value: string) => /^(#|rgb|var\(--[a-z]+-accent)/.test(value);

export default function KitchenSinkPage() {
  return (
    <section className="dl-card">
      <h1>Kitchen sink</h1>
      <p className="dl-muted">All design tokens. Colors show the theme you use now.</p>
      <ul className="tokens">
        {TOKENS.map(({ name, value }) => (
          <li key={name}>
            {isColor(value) ? <i style={{ background: `var(${name})` }} /> : null}
            <code>{name}</code>
            {isColor(value) ? null : <small>{value}</small>}
          </li>
        ))}
      </ul>
    </section>
  );
}
