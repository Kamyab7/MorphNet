export function flag(country: string): string {
  return /^[A-Z]{2}$/.test(country)
    ? String.fromCodePoint(...[...country].map(char => 127397 + char.charCodeAt(0)))
    : "🌐";
}
