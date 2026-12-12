<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

import { formatBytes } from '@/utils/format'

import type { StatisticsBucket } from '@/types/statistics'

import { trafficPath } from './trend'

const { t } = useI18n()
const props = defineProps<{ points: StatisticsBucket[]; step: number }>()
const peak = computed(() => Math.max(0, ...props.points.map((p) => Math.max(p.upload, p.download))))
const focus = ref(0)
watch(
  () => props.points,
  (points) => {
    focus.value = points.findLastIndex((p) => p.seconds > 0)
  },
  { immediate: true },
)
const current = computed(() => props.points[focus.value])
function inspect(event: PointerEvent) {
  const rect = (event.currentTarget as SVGElement).getBoundingClientRect()
  focus.value = Math.round(
    Math.min(1, Math.max(0, (event.clientX - rect.left) / rect.width)) * (props.points.length - 1),
  )
}
const stamp = (p?: StatisticsBucket) =>
  p
    ? new Date(p.at * 1000).toLocaleString(undefined, {
        month: 'short',
        day: 'numeric',
        hour: '2-digit',
        minute: '2-digit',
      })
    : ''
</script>
<template>
  <div class="text-12">
    <div class="flex justify-between gap-8 flex-wrap">
      <span>{{ t('statistics.interval', [step / 60]) }} · {{ formatBytes(peak) }}</span>
      <span v-if="current">
        {{ stamp(current) }}
        <template v-if="current.seconds">
          <strong class="up"> ↑ {{ formatBytes(current.upload) }}</strong>
          <strong class="down"> ↓ {{ formatBytes(current.download) }}</strong>
        </template>
        <span v-else> · {{ t('statistics.gap') }}</span>
      </span>
    </div>
    <svg
      viewBox="0 0 1000 200"
      preserveAspectRatio="none"
      class="plot"
      role="img"
      :aria-label="t('statistics.trend')"
      @pointermove="inspect"
      @pointerdown="inspect"
    >
      <path
        v-for="y in [6, 53, 101, 148, 196]"
        :key="y"
        :d="'M0 ' + y + 'H1000'"
        stroke="currentColor"
        opacity=".1"
      />
      <path class="up" :d="trafficPath(points, 'upload', peak)" />
      <path class="down" :d="trafficPath(points, 'download', peak)" />
      <line
        v-if="current"
        :x1="(1000 * focus) / Math.max(points.length - 1, 1)"
        :x2="(1000 * focus) / Math.max(points.length - 1, 1)"
        y1="4"
        y2="196"
        stroke="currentColor"
        stroke-dasharray="3 4"
        opacity=".4"
      />
    </svg>
    <input
      v-model.number="focus"
      type="range"
      min="0"
      :max="points.length - 1"
      class="w-full"
      :aria-label="t('statistics.trend')"
    />
    <div class="flex justify-between text-muted">
      <span>{{ stamp(points[0]) }}</span
      ><span>{{ stamp(points.at(-1)) }}</span>
    </div>
  </div>
</template>
<style scoped>
.plot {
  width: 100%;
  height: clamp(140px, 22vh, 260px);
  display: block;
  cursor: crosshair;
}
.up {
  color: #c07822;
}
.down {
  color: #199e91;
}
path.up,
path.down {
  stroke: currentColor;
  fill: none;
  stroke-width: 2;
  stroke-linecap: round;
  vector-effect: non-scaling-stroke;
}
input {
  height: 6px;
  accent-color: #199e91;
}
</style>
