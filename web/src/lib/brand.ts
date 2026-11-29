import type { Brand, Config } from '../api/types'

export const DEFAULT_BRAND: Brand = {
  name: 'Pock Drive',
  url: '',
  mcp_name: 'pock-drive',
}

export function getBrand(config?: Pick<Config, 'brand'> | null): Brand {
  const b = config?.brand
  return {
    name: b?.name || DEFAULT_BRAND.name,
    url: b?.url || '',
    mcp_name: b?.mcp_name || DEFAULT_BRAND.mcp_name,
  }
}
