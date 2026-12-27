import { Switch } from '@/components/liquid-glass/controls/Switch'
import { useTheme } from './theme'

// The kit paints its track on a canvas, so it needs the colour itself, not a variable.
const RED = { dark: '#d8394f', light: '#c2213a' }

/** A glass switch in the site's red. `bare` keeps the name for assistive technology only. */
export function Toggle({
  label,
  description,
  checked,
  onChange,
  disabled,
  bare = false,
}: {
  label: string
  description?: string
  checked: boolean
  onChange: (checked: boolean) => void
  disabled?: boolean
  bare?: boolean
}) {
  const theme = useTheme()
  return (
    <span className={bare ? 'toggle-bare' : undefined}>
      <Switch label={label} description={description} checked={checked} onChange={onChange} disabled={disabled} color={RED[theme]} />
    </span>
  )
}
