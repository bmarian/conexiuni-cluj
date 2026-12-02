import {computed, ref, watch} from 'vue'
import {useRoute, useRouter} from 'vue-router'
import {useUserStore} from '@/stores/user.ts'
import {cityChoice, currentCity, nearestCity} from '@/utils/city.ts'

export function useNearestCity() {
  const route = useRoute()
  const router = useRouter()
  const userStore = useUserStore()
  const nearest = computed(() => userStore.rawLocation && nearestCity(userStore.rawLocation.latitude, userStore.rawLocation.longitude))
  const pending = ref<string | null>(null)

  watch(nearest, (slug) => (pending.value = slug ?? null))
  watch([pending, () => route.name], ([slug, name]) => {
    if (!slug || name !== 'home') return
    pending.value = null
    if (!cityChoice.value && slug !== currentCity.value) void router.replace(`/${slug}/`)
  })
}
