import api from './client'
import type { Info, Phone } from './types'

export const infoApi = {
  get: () => api.get<Info>('/info'),
  phone: () => api.get<Phone>('/phone'),
  caURL: '/api/ca.pem',
}
