import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { errorMessage } from '../../api/client'
import { govApi, govKeys, type AutoPause, type Settings } from '../../api/governance'
import { choiceOf, choiceValue, DaysChoice, type DaysChoiceValue } from '../../components/Archive'
import { toast } from '../../components/Toast'
import { Button, ErrorState, Field, Select, Spinner, Switch, TextInput } from '../../components/ui'
import { archiveRuleError, formatDays, settingsPatch, settingsProblem } from '../../lib/governance'

/** Admin → Settings: trash auto-purge and the mass-delete / ransomware guard. */
export function SettingsTab() {
  const q = useQuery({ queryKey: govKeys.settings, queryFn: ({ signal }) => govApi.settings(signal) })
  if (q.isPending) return <Spinner label="Loading settings" />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  return (
    <>
      <SettingsForm saved={q.data} />
      {q.data.archive && <ArchiveCard saved={q.data.archive} />}
    </>
  )
}

/** The site defaults for archive tiers: shown only when the feature is on. Folders can set their own. */
function ArchiveCard({ saved }: { saved: NonNullable<Settings['archive']> }) {
  const qc = useQueryClient()
  const [a, setA] = useState<DaysChoiceValue>(() => choiceOf(saved.archive_after_days))
  const [d, setD] = useState<DaysChoiceValue>(() => choiceOf(saved.deep_archive_after_days))
  useEffect(() => {
    setA(choiceOf(saved.archive_after_days))
    setD(choiceOf(saved.deep_archive_after_days))
  }, [saved.archive_after_days, saved.deep_archive_after_days])
  const av = choiceValue(a)
  const dv = choiceValue(d)
  const rule = av !== undefined && dv !== undefined ? archiveRuleError(av ?? 0, dv ?? 0) : null
  const valid = av !== undefined && dv !== undefined && !rule
  const changed = av !== saved.archive_after_days || dv !== saved.deep_archive_after_days
  const m = useMutation({
    mutationFn: () => govApi.updateSettings({ archive: { archive_after_days: av as number, deep_archive_after_days: dv as number } }),
    onSuccess: (s) => {
      qc.setQueryData(govKeys.settings, s)
      toast('Archive defaults saved.', { tone: 'success' })
    },
    onError: (e) => toast(`Couldn’t save the archive defaults. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  return (
    <section className="panel">
      <form
        className="settings"
        onSubmit={(e) => {
          e.preventDefault()
          if (valid && changed && !m.isPending) m.mutate()
        }}
      >
        <section className="overview-card settings-card">
          <h2 className="overview-h">Archiving</h2>
          <p className="section-lede">
            Files in a folder move to cheaper storage after this long with no changes or opens, and still open as usual. Past the second number they go to deep archive, where
            opening the original takes hours and has to be requested. These are the defaults; a manager can set different numbers on any folder.
          </p>
          <DaysChoice
            legend="Archive after (days)"
            hint="Files in a folder move to Archive together once nothing in it has been added or opened for this long. They open as usual."
            value={a}
            onChange={setA}
            disabled={m.isPending}
          />
          <DaysChoice legend="Deep archive after (days)" hint="Deep archive costs least, but a file must be restored before it opens, which takes hours." value={d} onChange={setD} disabled={m.isPending} />
          {rule && (
            <p className="form-error" role="alert">
              {rule}
            </p>
          )}
        </section>
        <div className="settings-actions">
          <Button variant="primary" type="submit" busy={m.isPending} disabled={!valid || !changed}>
            Save archive defaults
          </Button>
        </div>
      </form>
    </section>
  )
}

type Draft = { trash_purge_days: string; guard: Omit<Settings['guard'], 'window_minutes' | 'delete_threshold' | 'overwrite_threshold' | 'suspicious_threshold'> & Record<'window_minutes' | 'delete_threshold' | 'overwrite_threshold' | 'suspicious_threshold', string> }

const toDraft = (s: Settings): Draft => ({
  trash_purge_days: String(s.trash_purge_days),
  guard: {
    enabled: s.guard.enabled,
    auto_pause: s.guard.auto_pause,
    window_minutes: String(s.guard.window_minutes),
    delete_threshold: String(s.guard.delete_threshold),
    overwrite_threshold: String(s.guard.overwrite_threshold),
    suspicious_threshold: String(s.guard.suspicious_threshold),
  },
})

const fromDraft = (d: Draft): Settings => ({
  trash_purge_days: Number(d.trash_purge_days || 0),
  guard: {
    enabled: d.guard.enabled,
    auto_pause: d.guard.auto_pause,
    window_minutes: Number(d.guard.window_minutes),
    delete_threshold: Number(d.guard.delete_threshold),
    overwrite_threshold: Number(d.guard.overwrite_threshold),
    suspicious_threshold: Number(d.guard.suspicious_threshold),
  },
})

function SettingsForm({ saved }: { saved: Settings }) {
  const qc = useQueryClient()
  const [d, setD] = useState<Draft>(() => toDraft(saved))
  // Reset when the values this form mirrors change, not whenever the cached settings object is replaced
  // (saving the Archiving card below replaces it, and would drop edits made here).
  const mirrored = JSON.stringify(toDraft(saved))
  useEffect(() => setD(JSON.parse(mirrored) as Draft), [mirrored])
  const next = fromDraft(d)
  const problem = settingsProblem(next)
  const patch = problem ? null : settingsPatch(saved, next)
  const m = useMutation({
    mutationFn: () => govApi.updateSettings(patch!),
    onSuccess: (s) => {
      qc.setQueryData(govKeys.settings, s)
      toast('Settings saved.', { tone: 'success' })
    },
    onError: (e) => toast(`Couldn’t save the settings. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const purgeOn = next.trash_purge_days > 0
  const g = (k: keyof Draft['guard'], v: string | boolean) => setD((x) => ({ ...x, guard: { ...x.guard, [k]: v } }))
  const num = (k: 'window_minutes' | 'delete_threshold' | 'overwrite_threshold' | 'suspicious_threshold', label: string, hint: string, max: number) => (
    <Field label={label} hint={hint} htmlFor={`set-${k}`}>
      <TextInput id={`set-${k}`} type="number" inputMode="numeric" min={1} max={max} step={1} value={d.guard[k]} disabled={!d.guard.enabled} onChange={(e) => g(k, e.target.value)} />
    </Field>
  )

  return (
    <section className="panel">
      <form
        className="settings"
        onSubmit={(e) => {
          e.preventDefault()
          if (patch && !m.isPending) m.mutate()
        }}
      >
        <section className="overview-card settings-card">
          <h2 className="overview-h">Trash</h2>
          <Switch
            checked={purgeOn}
            label="Empty the trash automatically"
            description="Items are deleted forever this long after they were trashed. Anything under a legal hold or still in a retention period is skipped."
            onChange={(v) => setD((x) => ({ ...x, trash_purge_days: v ? (Number(x.trash_purge_days) > 0 ? x.trash_purge_days : '30') : '0' }))}
          />
          {purgeOn && (
            <div className="form-grid">
              <Field label="After (days)" hint={`Trashed items go after ${formatDays(next.trash_purge_days)}.`} htmlFor="set-purge">
                <TextInput id="set-purge" type="number" inputMode="numeric" min={1} max={3650} step={1} value={d.trash_purge_days} onChange={(e) => setD((x) => ({ ...x, trash_purge_days: e.target.value }))} />
              </Field>
            </div>
          )}
        </section>

        <section className="overview-card settings-card">
          <h2 className="overview-h">Mass-delete and ransomware guard</h2>
          <p className="section-lede">
            Every minute the guard looks at each person’s changes in the window. When one crosses a threshold it opens an incident (admins are told by webhook) and can pause
            the person’s changes until an admin looks.
          </p>
          <Switch checked={d.guard.enabled} label="Watch for unusual changes" onChange={(v) => g('enabled', v)} />
          <div className="form-grid settings-grid">
            {num('window_minutes', 'Window (minutes)', 'How far back each check counts.', 1440)}
            {num('delete_threshold', 'Deletes', 'Trashed plus deleted forever in the window.', 1_000_000)}
            {num('overwrite_threshold', 'Overwrites', 'New versions of existing files in the window.', 1_000_000)}
            {num('suspicious_threshold', 'Suspicious changes', 'Extensions changed by rename, or content turned random-looking.', 1_000_000)}
          </div>
          <Field label="Pause the person’s changes" htmlFor="set-pause" hint="Paused people can still open and download; every change is refused until an admin resumes them.">
            <Select id="set-pause" value={d.guard.auto_pause} disabled={!d.guard.enabled} onChange={(e) => g('auto_pause', e.target.value as AutoPause)}>
              <option value="suspicious">Only when it looks like ransomware</option>
              <option value="all">On every incident</option>
              <option value="off">Never, just report it</option>
            </Select>
          </Field>
        </section>

        {problem && (
          <p className="form-error" role="alert">
            {problem}
          </p>
        )}
        <div className="settings-actions">
          <Button variant="ghost" disabled={!settingsPatch(saved, next) || m.isPending} onClick={() => setD(toDraft(saved))}>
            Discard changes
          </Button>
          <Button variant="primary" type="submit" busy={m.isPending} disabled={!patch}>
            Save settings
          </Button>
        </div>
      </form>
    </section>
  )
}
