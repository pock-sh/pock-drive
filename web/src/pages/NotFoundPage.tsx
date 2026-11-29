import { useNavigate } from 'react-router'
import { Button, EmptyState } from '../components/ui'

export function NotFoundPage() {
  const navigate = useNavigate()
  return (
    <div className="page-center">
      <EmptyState icon="search" title="There’s no page here" action={<Button onClick={() => navigate('/')}>Go to Drive</Button>}>
        Check the address, or search for what you need.
      </EmptyState>
    </div>
  )
}
