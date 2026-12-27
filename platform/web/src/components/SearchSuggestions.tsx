import { IconSearch } from './icons'

/** Three rows keep the results beneath the field visible. */
export const SUGGESTION_LIMIT = 3

export function SearchSuggestions({
  items,
  activeIndex,
  onPick,
}: {
  items: string[]
  activeIndex: number
  onPick: (term: string) => void
}) {
  if (items.length === 0) return null
  return (
    <div className="suggest-menu" role="listbox" aria-label="Arama önerileri">
      {items.slice(0, SUGGESTION_LIMIT).map((term, i) => (
        <button
          key={term}
          type="button"
          role="option"
          aria-selected={i === activeIndex}
          className={`suggest-item ${i === activeIndex ? 'is-active' : ''}`}
          onMouseDown={(e) => {
            // Pick before input blur dismisses the list.
            e.preventDefault()
            onPick(term)
          }}
        >
          <IconSearch size={14} />
          <span>{term}</span>
        </button>
      ))}
    </div>
  )
}
