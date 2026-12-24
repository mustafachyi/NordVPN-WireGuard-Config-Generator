<script setup>
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useUI } from '@/composables/useUI'
import Icon from '@/components/Icon.vue'

const ui = useUI()
const dialog = ref(null)

onMounted(() => dialog.value.showModal())
onBeforeUnmount(() => dialog.value.close())
</script>

<template>
  <dialog
    ref="dialog"
    class="fixed inset-0 m-auto w-full max-w-sm overflow-visible bg-transparent backdrop:bg-nord-bg-overlay"
    @cancel.prevent="ui.closeQr"
    aria-labelledby="qr-title"
    @click="ui.closeQr"
  >
    <div
      class="relative bg-app-bg rounded-lg border border-app-border overflow-hidden mx-4 sm:mx-0"
      @click.stop
    >
      <div class="bg-nord-bg-overlay-light px-3 py-1.5 text-xs font-medium border-b border-app-border flex items-center justify-between text-nord-text-primary">
        <span id="qr-title">{{ ui.selectedServer.value?.displayName }}</span>
        <button
          type="button"
          aria-label="Close QR code"
          class="p-1 rounded hover:bg-nord-bg-hover"
          @click="ui.closeQr"
        >
          <Icon name="close" class="w-3.5 h-3.5" />
        </button>
      </div>

      <div class="p-6 flex justify-center">
        <img
          :src="ui.qrUrl.value"
          :alt="`WireGuard QR code for ${ui.selectedServer.value?.displayName || 'server'}`"
          class="w-50 h-50 rounded"
        >
      </div>
    </div>
  </dialog>
</template>
