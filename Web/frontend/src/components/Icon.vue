<script>
const VIEW_BOXES = {
  downloadConfig: '0 0 48 48',
  menu: '0 0 50 50',
  github: '0 0 98 96',
}
</script>

<script setup>
import { icons } from '@/utils/icons'

defineProps({
  name: { type: String, required: true },
})
</script>

<template>
  <svg
    :viewBox="VIEW_BOXES[name] || '0 0 24 24'"
    fill="currentColor"
    role="presentation"
    aria-hidden="true"
  >
    <path :d="icons[name]" />
  </svg>
</template>
