import { Link } from 'react-router-dom';
import { Illustration } from '../components/Illustration';
import { PageHeader } from '../components/Page';
import type { NavArea } from '../nav';
import './NotBuiltPage.css';

export function NotBuiltPage({ area }: { area: NavArea }) {
  return (
    <div className="page">
      <PageHeader eyebrow="Not built yet" title={area.label} />
      <section className="panel notbuilt" aria-labelledby="nb-h">
        <Illustration kind="build" size={168} />
        <div className="notbuilt-text">
          <h2 id="nb-h">This screen is not built yet</h2>
          <p className="muted">It is planned for a later stage of the admin application. When it exists it will:</p>
          <ul>
            {(area.plans ?? []).map((p) => (
              <li key={p}>{p}</li>
            ))}
          </ul>
          <p>
            <Link to="/catalog">Go to the tool catalog</Link>
          </p>
        </div>
      </section>
    </div>
  );
}
