import { inject, onScopeDispose, provide, type ComputedRef, type InjectionKey } from 'vue'

type Validation = ComputedRef<string>
const editors: InjectionKey<Set<Validation>> = Symbol('key validation')

// Invalid rows are drafts and cannot be represented by an object. A parent
// must check the editors before submitting its last valid model.
export function useKeyValidation() {
  const fields = new Set<Validation>()
  provide(editors, fields)
  return () => {
    for (const field of fields) if (field.value) return field.value
    return ''
  }
}

export function registerKeyValidation(error: Validation) {
  const fields = inject(editors, undefined)
  fields?.add(error)
  onScopeDispose(() => fields?.delete(error))
}
