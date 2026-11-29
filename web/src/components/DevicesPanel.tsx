import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from '../api/client'
import { keys } from '../api/queries'
import type { Device } from '../api/types'
import { appLabel, deviceHealth, HEALTH_LABEL, stateLabel, type DeviceHealth } from '../lib/devices'
import { formatDateTime, formatRelative } from '../lib/format'
import { ConfirmDialog } from './Dialog'
import { toast } from './Toast'
import { Avatar, Badge, Button, EmptyState, ErrorState, Spinner } from './ui'

const HEALTH_TONE: Record<DeviceHealth, 'neutral' | 'accent' | 'warn' | 'danger'> = {
  ok: 'accent',
  waiting: 'neutral',
  offline: 'warn',
  error: 'danger',
  revoked: 'neutral',
}

/**
 * Linked drive apps. `scope="mine"` lists the signed-in person's devices;
 * `scope="admin"` lists everyone's (plus those unlinked in the last 30 days).
 */
export function DevicesPanel({ scope }: { scope: 'mine' | 'admin' }) {
  const qc = useQueryClient()
  const admin = scope === 'admin'
  const key = admin ? keys.adminDevices : keys.devices
  const devices = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => (admin ? api.adminDevices(signal) : api.devices(signal)),
    refetchInterval: 30_000,
  })
  const [unlinking, setUnlinking] = useState<Device | null>(null)
  const unlink = useMutation({
    mutationFn: (d: Device) => api.unlinkDevice(d.id),
    onSuccess: (_v, d) => toast(`Unlinked ${d.machine}. The drive app there is signed out now.`),
    onError: (e, d) => toast(`Couldn’t unlink ${d.machine}. ${errorMessage(e)}`, { tone: 'danger' }),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: keys.devices })
      void qc.invalidateQueries({ queryKey: keys.adminDevices })
    },
  })
  const now = new Date()

  return (
    <>
      {devices.isPending ? (
        <Spinner label="Loading devices" />
      ) : devices.isError ? (
        <ErrorState error={devices.error} onRetry={() => void devices.refetch()} />
      ) : devices.data.items.length === 0 ? (
        <EmptyState icon="monitor" title={admin ? 'No drive apps linked yet' : 'No computers linked'}>
          {admin ? 'Computers appear here once someone links the drive app.' : 'Install the drive app and sign in from it to mount the drive as a disk.'}
        </EmptyState>
      ) : (
        <div className="table-wrap">
          <table className="table devices">
            <thead>
              <tr>
                {admin && <th>Person</th>}
                <th>Computer</th>
                <th>Status</th>
                <th>Access</th>
                <th>Version</th>
                <th>Last heard from</th>
                <th className="table-act">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {devices.data.items.map((d) => {
                const health = deviceHealth(d, now)
                return (
                  <tr key={d.id} className={health === 'revoked' ? 'is-dead' : undefined}>
                    {admin && (
                      <td>
                        <div className="person">
                          <Avatar name={d.user?.name} size={24} />
                          <span>{d.user?.name ?? 'Unknown'}</span>
                        </div>
                      </td>
                    )}
                    <td>
                      <span className="device-name">{d.machine}</span>
                      <span className="device-sub">
                        {appLabel(d)}
                        {d.mount_path && <> · {d.mount_path}</>}
                      </span>
                    </td>
                    <td>
                      <span className="device-status">
                        <Badge tone={HEALTH_TONE[health]}>{HEALTH_LABEL[health]}</Badge>
                        {health !== 'revoked' && health !== 'waiting' && stateLabel(d.state) !== HEALTH_LABEL[health] && <span className="muted">{stateLabel(d.state)}</span>}
                      </span>
                      {d.error_code && health !== 'revoked' && <code className="device-error">{d.error_code}</code>}
                    </td>
                    <td>{d.read_only ? 'Read only' : 'Read and write'}</td>
                    <td className="muted">{d.app_version || '—'}</td>
                    <td title={d.last_heartbeat_at ? formatDateTime(d.last_heartbeat_at) : undefined}>
                      {d.last_heartbeat_at ? formatRelative(d.last_heartbeat_at, now) : 'Never'}
                    </td>
                    <td className="table-act">
                      {health === 'revoked' ? (
                        <span className="muted" title={d.revoked_at ? formatDateTime(d.revoked_at) : undefined}>
                          {d.revoked_at ? `Unlinked ${formatRelative(d.revoked_at, now)}` : 'Unlinked'}
                        </span>
                      ) : (
                        <Button size="s" variant="danger-ghost" onClick={() => setUnlinking(d)}>
                          Unlink
                        </Button>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      <ConfirmDialog
        open={!!unlinking}
        onClose={() => setUnlinking(null)}
        title={`Unlink ${unlinking?.machine ?? 'this computer'}?`}
        confirmLabel="Unlink"
        danger
        busy={unlink.isPending}
        onConfirm={() => {
          if (unlinking) unlink.mutate(unlinking)
          setUnlinking(null)
        }}
      >
        <p className="dialog-copy">
          The drive app on {unlinking?.machine ?? 'this computer'}
          {admin && unlinking?.user ? ` (${unlinking.user.name})` : ''} is signed out straight away and the mounted drive disappears. Files already
          saved to the drive stay. {admin ? 'They' : 'You'} can link it again from the app.
        </p>
      </ConfirmDialog>
    </>
  )
}
