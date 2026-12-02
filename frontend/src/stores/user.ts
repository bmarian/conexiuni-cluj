import {computed, ref} from 'vue'
import {defineStore} from 'pinia'
import type {UserLocation} from '@/types/tranzy.ts'
import {useSettingsStore} from './settings'
import {inCity} from '@/utils/city.ts'

export const useUserStore = defineStore('user', () => {
  const rawLocation = ref<UserLocation | null>(null)
  // From another city, nothing here is near the person.
  const userLocation = computed(() => {
    const loc = rawLocation.value
    return loc && inCity(loc.latitude, loc.longitude) ? loc : null
  })
  const hasLocationPermission = ref(false)
  const isLocating = ref(false)
  const positionWatchId = ref<number | null>(null)
  const setUserLocation = (lat: number, lon: number) => {
    rawLocation.value = {
      latitude: lat,
      longitude: lon,
    }
  }
  const setHasLocationPermission = (permission: boolean) => {
    hasLocationPermission.value = permission
  }
  const setIsLocating = (locating: boolean) => {
    isLocating.value = locating
  }
  const clearUserLocation = () => {
    rawLocation.value = null
  }

  const userTime = ref<Date | null>(null)
  const timerIntervalId = ref<ReturnType<typeof setInterval> | null>(null)
  const startTimeTracker = () => {
    userTime.value = new Date()
    timerIntervalId.value = setInterval(() => {
      userTime.value = new Date()
    }, 10000)
  }

  const isDarkMode = computed(() => useSettingsStore().isDark)

  return {
    rawLocation,
    userLocation,
    hasLocationPermission,
    isLocating,
    userTime,
    isDarkMode,

    setUserLocation,
    clearUserLocation,
    setHasLocationPermission,
    setIsLocating,
    startTimeTracker,

    positionWatchId,
    timerIntervalId,
  }
})
