<script setup lang="ts">
import {computed} from 'vue'
import {useI18n} from 'vue-i18n'
import type {Route} from '@/types/tranzy.ts'
import {ScheduleIcon} from '@/utils/icons.ts'
import ActionChips from '@/components/ui/ActionChips.vue'
import RouteRow from '@/components/rows/RouteRow.vue'

const props = defineProps<{line: Route; timetable: boolean}>()
const emit = defineEmits<{open: [timetable: boolean]}>()

const {t} = useI18n()

const actions = computed(() => [
  {label: t('timetable'), icon: ScheduleIcon, selected: props.timetable, kbd: 'best-timetable', onClick: () => emit('open', true)},
])
</script>

<template>
  <RouteRow :name="line.route_short_name" :color="line.route_color" :title="line.route_long_name" data-kbd-item="best-line" @open="emit('open', timetable)" />
  <ActionChips :actions="actions" class="chips" />
</template>

<style scoped>
.chips {
  padding: 0 16px 8px 68px;
}
</style>
