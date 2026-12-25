import type { DegreeProgress } from '../lib/api';
import { degreeTally } from '../lib/home';
import Progress from '../components/Progress';

export default function DegreePanel({ degree }: { degree: DegreeProgress }) {
  const { complete, total } = degreeTally(degree);
  return (
    <section className="dl-card" aria-labelledby="degree-heading">
      <h2 id="degree-heading">
        {/degree/i.test(degree.title) ? degree.title : `${degree.title} degree`}
      </h2>
      <Progress percent={total > 0 ? (complete / total) * 100 : 0} />
      <p className="dl-muted small">
        {complete} of {total} {total === 1 ? 'course' : 'courses'} complete
      </p>
    </section>
  );
}
