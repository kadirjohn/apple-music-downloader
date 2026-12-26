import { toast } from '@/components/liquid-glass/glass-toast'

type Extra = { description?: string; action?: { label: string; onAction: () => void } }

/** Tell the person that something they did has happened. */
export const notify = (message: string, extra?: Extra) => void toast.success(message, extra)

/** Something they should know, that is neither a success nor a failure. */
export const inform = (message: string, extra?: Extra) => void toast.info(message, extra)

/** Something failed. It stays longer than the rest, because it has to be read. */
export const warn = (message: string, extra?: Extra) => void toast.error(message, { duration: 9000, ...extra })
