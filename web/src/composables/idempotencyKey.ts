import { onMounted, ref } from 'vue'
import { api } from '../api'

// The key of the next submit, fetched from the server when the form opens (the
// "hidden field"). Retries and double clicks reuse it; call refresh() after a
// successful submit so the next action gets a new one.
export function useIdempotencyKey() {
  const key = ref('')
  // Never throws: an empty key is fetched again by ensure() at submit time.
  const refresh = async () => {
    key.value = await api.idempotencyKey().catch(() => '')
  }
  const ensure = async () => {
    if (!key.value) key.value = await api.idempotencyKey()
    return key.value
  }
  onMounted(refresh)
  return { refresh, ensure }
}
