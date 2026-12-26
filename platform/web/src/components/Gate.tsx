import type { ReactNode } from 'react'
import { IconMusic } from './icons'

/** The frame of the pages before an account: the mark, one question and nothing else. */
export function Gate({ title, lede, children }: { title: string; lede?: ReactNode; children: ReactNode }) {
  return (
    <main className="gate">
      <div className="ambience" aria-hidden="true" />
      <div>
        <span className="brand-mark" aria-hidden="true">
          <IconMusic size={32} />
        </span>
        <h1>{title}</h1>
        {lede && <p className="lede">{lede}</p>}
        {children}
      </div>
    </main>
  )
}
