import type { ButtonHTMLAttributes, ReactElement, ReactNode } from 'react'
import { GlassButton, type GlassButtonProps } from '@/components/liquid-glass/glass-button'

type Variant = 'primary' | 'glass' | 'plain' | 'ghost' | 'danger'

type Props = Omit<GlassButtonProps, 'material' | 'size' | 'icon' | 'iconPosition' | 'children'> & {
  /**
   * `primary`: the one main action, red glass. `glass`: a page's other actions.
   * `plain`, `ghost`, `danger`: the same shape without a lens, for rows and tables.
   */
  variant?: Variant
  size?: 'sm' | 'md' | 'lg'
  icon?: ReactNode
  /** Only an icon: give it an `aria-label`. */
  iconOnly?: boolean
  busy?: boolean
  children?: ReactNode
}

const ICON_WIDTH = { sm: 'w-8 !px-0', md: 'w-10 !px-0', lg: 'w-12 !px-0' }

export function Button({ variant = 'plain', size = 'md', icon, iconOnly, busy, className = '', children, asChild, type = 'button', ...rest }: Props) {
  const mark = busy ? <span className="spinner" /> : icon
  if (variant === 'primary' || variant === 'glass') {
    const look = variant === 'primary' ? 'primary btn-primary' : 'btn-glass'
    return (
      <GlassButton
        material={variant === 'primary' ? 'tinted' : 'clear'}
        size={size}
        icon={children === undefined ? undefined : mark}
        iconPosition="start"
        asChild={asChild}
        type={type}
        className={`${look} ${iconOnly ? ICON_WIDTH[size] : ''} ${className}`}
        {...rest}
      >
        {(children ?? mark) as ReactElement}
      </GlassButton>
    )
  }
  const tone = variant === 'plain' ? '' : variant
  return (
    <button className={`btn ${tone} ${size === 'sm' ? 'sm' : ''} ${iconOnly ? 'icon' : ''} ${className}`} type={type} {...(rest as ButtonHTMLAttributes<HTMLButtonElement>)}>
      {mark}
      {children}
    </button>
  )
}
