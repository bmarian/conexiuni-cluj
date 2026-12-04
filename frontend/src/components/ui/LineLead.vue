<script setup lang="ts">
import LineBadge from '@/components/ui/LineBadge.vue'

const {as = 'span', wrap = false} = defineProps<{name: string; color?: string; title: string; as?: 'h1' | 'span'; wrap?: boolean}>()
</script>

<template>
  <LineBadge :name :color :height="32" :min-width="40" :corner="10" class="ml-1 shrink-0" />
  <span v-if="$slots.icon" class="ml-2 flex shrink-0"><slot name="icon" /></span>
  <span class="slot">
    <Transition name="lead-swap">
      <component :is="as" :key="title" class="title text-title-medium" :class="{'is-wrapped': wrap}">{{ title }}</component>
    </Transition>
  </span>
</template>

<style scoped>
.slot {
  display: grid;
  flex: 1;
  align-self: stretch;
  align-items: center;
  min-width: 0;
  overflow: hidden;
}

.title {
  grid-area: 1 / 1;
  padding: 0 8px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.title.is-wrapped {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  line-height: var(--text-title-small--line-height);
  white-space: normal;
}

.lead-swap-enter-active,
.lead-swap-leave-active {
  transition:
    opacity var(--spring-fast-ms) linear,
    translate var(--spring-fast-ms) var(--spring-fast);
}

.lead-swap-enter-from {
  opacity: 0;
  translate: 0 50%;
}

.lead-swap-leave-to {
  opacity: 0;
  translate: 0 -50%;
}
</style>
