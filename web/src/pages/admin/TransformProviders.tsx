import type { Operation, Port, Provider } from '../../api/transforms'
import { toast } from '../../components/Toast'
import { Badge, EmptyState } from '../../components/ui'
import { copyText } from '../../lib/keys'
import { describeField, schemaFields } from '../../lib/schemaForm'
import { ClassBadge, LoadState, classMeaning, useProviders } from './TransformsShared'

/** Admin › Transforms › Providers: what the workers can do, as they registered it. Read only. */
export function TransformProviders() {
  const providers = useProviders()
  return (
    <section className="panel">
      <p className="section-lede">
        Providers are the programs on the workers that do the work. Each registers its operations and a digest that changes whenever its output could; a new
        digest makes every file it made rebuild on its next read.
      </p>
      <ul className="tf-class-legend" aria-label="How operations run">
        {(['inline', 'job', 'dedicated'] as const).map((c) => (
          <li key={c}>
            <ClassBadge cls={c} /> <span className="muted">{classMeaning(c)}</span>
          </li>
        ))}
      </ul>
      <LoadState query={providers} label="Loading providers">
        {() => {
          const items = providers.data?.items ?? []
          if (!items.length)
            return (
              <EmptyState icon="cube" title="No providers registered">
                A worker registers its providers when it starts, and again every minute. If none is listed, no worker with transforms is running.
              </EmptyState>
            )
          return (
            <div className="tf-providers">
              {items.map((p) => (
                <ProviderCard key={p.id} provider={p} />
              ))}
            </div>
          )
        }}
      </LoadState>
    </section>
  )
}

function ProviderCard({ provider: p }: { provider: Provider }) {
  const copy = async () => toast((await copyText(p.digest)) ? 'Digest copied' : 'Couldn’t copy')
  return (
    <article className="tf-card" aria-labelledby={`tf-prov-${p.id}`}>
      <header className="tf-card-head">
        <h2 id={`tf-prov-${p.id}`} className="tf-card-title">
          {p.id}
        </h2>
        {p.available ? (
          <Badge tone="accent" icon="check">
            Available
          </Badge>
        ) : (
          <Badge tone="danger" icon="alert" title="No worker has checked in for this provider in the last 5 minutes. Built files still serve; new builds wait.">
            Unavailable
          </Badge>
        )}
        <span className="panel-bar-gap" />
        <button type="button" className="tf-digest" title={`Digest ${p.digest}. Click to copy.`} onClick={() => void copy()}>
          digest <code>{p.digest.slice(0, 12)}</code>
        </button>
      </header>
      {!p.available && <p className="tf-note is-warn">No worker has checked in for this provider in the last 5 minutes. Files it already made still open; new ones can’t be made.</p>}
      <div className="tf-ops">
        {(p.operations ?? []).map((op) => (
          <OperationRow key={op.id} op={op} />
        ))}
      </div>
    </article>
  )
}

function ports(list: Port[] | null | undefined) {
  if (!list?.length) return <span className="muted">none</span>
  return list.map((port, i) => (
    <span key={port.name}>
      {i > 0 && ', '}
      <code>{port.name}</code> <span className="muted">{port.set ? `${port.kind || 'any'} files` : port.kind || 'any'}</span>
    </span>
  ))
}

function OperationRow({ op }: { op: Operation }) {
  const fields = schemaFields(op.settings)
  return (
    <section className="tf-op" aria-label={op.id}>
      <div className="tf-op-head">
        <code className="tf-op-id">{op.id}</code>
        <ClassBadge cls={op.class} />
        {!op.deterministic && (
          <Badge tone="warn" title="Running it twice may give different bytes; the first result is kept as the answer.">
            Not deterministic
          </Badge>
        )}
      </div>
      <dl className="tf-dl">
        <dt>Takes</dt>
        <dd>{ports(op.inputs)}</dd>
        <dt>Makes</dt>
        <dd>{ports(op.outputs)}</dd>
        <dt>Limits</dt>
        <dd>
          {op.timeout_seconds} s, {op.memory_mb >= 1024 ? `${+(op.memory_mb / 1024).toFixed(1)} GB` : `${op.memory_mb} MB`} memory
        </dd>
        <dt>Settings</dt>
        <dd>
          {fields.length === 0 ? (
            <span className="muted">none</span>
          ) : (
            <ul className="tf-setting-list">
              {fields.map((f) => (
                <li key={f.key}>
                  <code>{f.key}</code> {describeField(f)}
                  {f.description && <span className="muted"> {f.description}</span>}
                </li>
              ))}
            </ul>
          )}
        </dd>
      </dl>
    </section>
  )
}
