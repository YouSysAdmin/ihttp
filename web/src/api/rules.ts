import api from './client'
import type { RuleHits, RuleVar } from './types'

// The rules themselves are project settings - projectsApi.putRules -
// and this is only the runtime side of them: what the capture rules
// have read so far, and how often each rule acted.
export const rulesApi = {
  variables: () => api.get<{ variables: RuleVar[] }>('/rules/variables'),
  clearVariables: () => api.delete('/rules/variables'),
  stats: () => api.get<{ stats: RuleHits[] }>('/rules/stats'),
  // Starts a rule over, as if it had just been switched on.
  rearm: (id: string) => api.post(`/rules/${id}/rearm`),
}
