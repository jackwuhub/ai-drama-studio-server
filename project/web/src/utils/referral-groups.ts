import type { AdminReferral } from '../api'

export interface ReferralGroup {
  upstream_user_id: string
  upstream_account: string
  downstream: Pick<AdminReferral, 'downstream_user_id' | 'downstream_account' | 'bound_at'>[]
}

// Only group the bindings already fetched from the server. A downstream is never
// treated as an upstream here, and a server cursor can split one group across pages.
export function groupLoadedReferrals(bindings: readonly AdminReferral[]): ReferralGroup[] {
  const groups = new Map<string, ReferralGroup>()
  const seen = new Map<string, Set<string>>()
  for (const binding of bindings) {
    let group = groups.get(binding.upstream_user_id)
    if (!group) {
      group = { upstream_user_id: binding.upstream_user_id, upstream_account: binding.upstream_account, downstream: [] }
      groups.set(binding.upstream_user_id, group)
      seen.set(binding.upstream_user_id, new Set())
    }
    if (seen.get(binding.upstream_user_id)!.has(binding.downstream_user_id)) continue
    seen.get(binding.upstream_user_id)!.add(binding.downstream_user_id)
    group.downstream.push({ downstream_user_id: binding.downstream_user_id, downstream_account: binding.downstream_account, bound_at: binding.bound_at })
  }
  return [...groups.values()]
}
