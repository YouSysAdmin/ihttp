import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { Rule } from '../api/types'

// A rule started on another page - from a log entry - and finished in
// the editor of the Rules page, which takes it when it opens.
export const useRuleDraftStore = defineStore('ruleDraft', () => {
  const offered = ref<Rule | null>(null)

  function offer(rule: Rule) {
    offered.value = rule
  }

  function take(): Rule | null {
    const rule = offered.value
    offered.value = null

    return rule
  }

  return { offered, offer, take }
})
