import { useSyncExternalStore } from 'react'
import {
  createConfirm,
  GlassDialog,
  GlassDialogClose,
  GlassDialogContent,
  GlassDialogDescription,
  GlassDialogFooter,
  GlassDialogTitle,
} from '@/components/liquid-glass/glass-dialog'

type Question = { title: string; description?: string; action: string }

const ask = createConfirm()
let question: Question = { title: '', action: '' }
const listeners = new Set<() => void>()

/** Ask before something that cannot be undone. Resolves to true only for an explicit yes. */
export function confirm(next: Question): Promise<boolean> {
  question = next
  listeners.forEach((fn) => fn())
  return ask()
}

const subscribe = (fn: () => void) => {
  listeners.add(fn)
  return () => listeners.delete(fn)
}

/** Rendered once by the shell. */
export function ConfirmHost() {
  const q = useSyncExternalStore(subscribe, () => question)
  return (
    <GlassDialog alert controller={ask.controller}>
      <GlassDialogContent>
        <GlassDialogTitle>{q.title}</GlassDialogTitle>
        {q.description && <GlassDialogDescription>{q.description}</GlassDialogDescription>}
        <GlassDialogFooter>
          <GlassDialogClose>Vazgeç</GlassDialogClose>
          <GlassDialogClose value="confirm" variant="solid" className="!bg-(--accent) !text-white">
            {q.action}
          </GlassDialogClose>
        </GlassDialogFooter>
      </GlassDialogContent>
    </GlassDialog>
  )
}
