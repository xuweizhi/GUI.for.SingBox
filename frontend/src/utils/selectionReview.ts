import type { SelectionApproval, SelectionReview } from '@/bridge/browser/go/bridge/App'

import SelectorReview from '@/components/_common/SelectorReview.vue'

import { modal } from './interaction'

export const reviewSelections = (review: SelectionReview) =>
  new Promise<SelectionApproval | undefined>((resolve) => {
    const m = modal({
      title: 'subscribes.apply.review',
      submit: false,
      cancelText: 'subscribes.apply.keep',
      afterDestroy: () => resolve(undefined),
    })
    m.setContent(SelectorReview, {
      review,
      accept: (choice: SelectionApproval) => {
        resolve(choice)
        void m.destroy()
      },
    }).open()
  })
