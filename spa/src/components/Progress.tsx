/** A thin bar. The number always stands next to it as text, so it is hidden from screen readers. */
export default function Progress({ percent }: { percent: number }) {
  return (
    <span className="dl-progress" aria-hidden="true">
      <i style={{ width: `${percent}%` }} />
    </span>
  );
}
