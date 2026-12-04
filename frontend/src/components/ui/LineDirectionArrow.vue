<script setup lang="ts">
import DirectionArrow from '@/components/ui/DirectionArrow.vue'
import {ArrowBackIcon, ArrowForwardIcon} from '@/utils/icons.ts'

defineProps<{direction: '0' | '1'; heading: number | null; on: boolean; still?: boolean}>()
</script>

<template>
  <DirectionArrow v-if="direction === '0'" :icon="ArrowForwardIcon" :rest="90" :heading :on :still />
  <DirectionArrow v-else :icon="ArrowBackIcon" :rest="270" :heading :on :still />
</template>
