import Link from '@docusaurus/Link';
import useBaseUrl from '@docusaurus/useBaseUrl';
import Layout from '@theme/Layout';
import ThemedImage from '@theme/ThemedImage';
import Figure from '@site/src/components/Figure';
import styles from './index.module.css';

const paths: [string, string, string, string][] = [
  ['/docs/learn/what-is-ikhnos', 'New here?', 'What is ikhnos?', 'A short introduction to what the project does and the limits of its current testing.'],
  ['/docs/journey/', 'Want to try it?', 'Your first hour', 'Install the server, connect a cluster, and see what the agent reports.'],
  ['/docs/getting-started/quickstart', 'Use Kubernetes and Helm?', 'Quickstart', 'The shorter set of steps for installing a trial server.'],
];

const features: [string, string][] = [
  ['Topology', 'Explore services, their dependencies, cluster machines, and sites in separate views.'],
  ['Cluster agents', 'Connect each cluster with a generated command, then approve the agent using a code from its pod log.'],
  ['History', 'Review recorded changes. Past views of the whole landscape require Neo4j.'],
  ['Optional telemetry', 'Choose metrics, logs, or traces to collect. FUSION can store them and Grafana can display them.'],
  ['Team access', 'Invite people with different roles and review administrative changes in the audit trail.'],
  ['Cluster links', 'Measure delay, loss, and jitter between clusters you choose to pair.'],
];

export default function Home() {
  const logo = useBaseUrl('/img/logo.svg');
  return (
    <Layout title="ikhnos" description="A research project for exploring Kubernetes clusters across cloud and edge sites.">
      <header className={styles.hero}>
        <div className={styles.heroInner}>
          <div className={styles.heroText}>
            <img src={logo} alt="" className={styles.mark} />
            <h1>Explore Kubernetes<br />across locations</h1>
            <p className={styles.lede}>
              ikhnos is an early research project for viewing services, machines, and connections across Kubernetes
              clusters. A read-only discovery agent in each cluster reports to one server; optional telemetry can be
              enabled separately.
            </p>
            <div className={styles.buttons}>
              <Link className="button button--primary button--lg" to="/docs/journey/">Your first hour</Link>
              <Link className="button button--secondary button--lg" to="/docs/learn/what-is-ikhnos">What is ikhnos?</Link>
              <Link className={styles.ghost} to="/docs/getting-started/quickstart">Quickstart →</Link>
            </div>
            <p className={styles.note}>An early, pre-1.0 research project. <Link to="/docs/project/status-and-limits">See what has and has not been tested</Link>.</p>
          </div>
          <div className={styles.heroShot}>
            <ThemedImage
              alt="The ikhnos topology view: a cloud cluster, a regional edge cluster and far-edge clusters with their services and the dependencies between them"
              sources={{light: useBaseUrl('/img/readme/topology-loop-light.webp'), dark: useBaseUrl('/img/readme/topology-loop-dark.webp')}}
            />
          </div>
        </div>
      </header>

      <main>
        <section className={styles.section}>
          <div className={styles.wrap}>
            <h2>What you can explore</h2>
            <div className={styles.grid4}>
              {features.map(([t, d]) => (
                <div key={t} className={styles.tile}>
                  <h3>{t}</h3>
                  <p>{d}</p>
                </div>
              ))}
            </div>
          </div>
        </section>

        <section className={styles.sectionAlt}>
          <div className={styles.wrap}>
            <h2>Start where you are</h2>
            <div className={styles.grid3}>
              {paths.map(([to, kicker, title, text]) => (
                <Link key={to} to={to} className={styles.path}>
                  <span className={styles.kicker}>{kicker}</span>
                  <span className={styles.pathTitle}>{title}</span>
                  <span className={styles.pathText}>{text}</span>
                </Link>
              ))}
            </div>
          </div>
        </section>

        <section className={styles.section}>
          <div className={styles.wrap}>
            <h2>How the parts connect</h2>
            <p className={styles.sub}>
              Each agent connects out to the server. Telemetry components are optional.
            </p>
            <Figure name="SystemAtAGlance" maxWidth={900} caption={<>The server does not connect into a cluster. <Link to="/docs/learn/how-it-works">Read how ikhnos works →</Link></>} />
          </div>
        </section>

        <section className={styles.sectionAlt}>
          <div className={styles.wrap}>
            <h2>A small research project</h2>
            <p className={styles.sub}>
              ikhnos is developed by a small team at <Link to="https://www.netmode.ntua.gr/">NETMODE, NTUA</Link>.
              The code is still changing, and testing on production clusters has not been done.
            </p>
            <p className={styles.sub}>
              Read the <Link to="/docs/project/status-and-limits">current status and limits</Link> before trying it on
              infrastructure you depend on. The source code and issue tracker are on <Link to="https://github.com/alexandrosst/ikhnos">GitHub</Link>.
            </p>
          </div>
        </section>


        <section className={styles.cta}>
          <div className={styles.wrap}>
            <h2>Try it</h2>
            <p>Use a local or test cluster and follow the guide that fits your experience. The Quickstart covers the trial setup; the guided path explains each step and what to expect.</p>
            <div className={styles.buttons}>
              <Link className="button button--primary button--lg" to="/docs/getting-started/quickstart">Quickstart</Link>
              <Link className="button button--secondary button--lg" to="/docs/journey/">Your first hour</Link>
            </div>
          </div>
        </section>
      </main>
    </Layout>
  );
}
