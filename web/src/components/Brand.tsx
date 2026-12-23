// The icon of the product: one eye asleep, one on watch. The same drawing
// as src/assets/icon.svg (browser tab).
export function BrandIcon({ size }: { size: number }) {
  return (
    <svg viewBox="0 0 64 64" width={size} height={size} className="shrink-0" aria-hidden data-testid="brand-icon">
      <rect width="64" height="64" fill="#4A4A4A" />
      <path d="M8 28a9 9 0 0 0 18 0" fill="none" stroke="#F2F2F2" strokeWidth="7" />
      <circle cx="46" cy="32" r="13" fill="#F2F2F2" />
      <circle cx="46" cy="32" r="5.5" fill="#4A4A4A" />
    </svg>
  );
}
