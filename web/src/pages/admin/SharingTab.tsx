import { useSearchParams } from 'react-router'
import { ShareActivityView } from '../../components/ShareActivityView'

/** Admin → Share links: every link in the drive, who opened it and from where. */
export function SharingTab() {
  const [params, setParams] = useSearchParams()
  const linkId = params.get('link')
  return (
    <section className="panel sharing-admin" aria-label="Share links">
      <ShareActivityView
        nodeId={null}
        linkId={linkId}
        onLink={(l) => {
          const p = new URLSearchParams(params)
          if (l) p.set('link', l)
          else p.delete('link')
          setParams(p, { replace: true })
        }}
      />
    </section>
  )
}
