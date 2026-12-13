// The stock page (#344) is /stocks/<SYMBOL>. Spread stockLink into a Link:
// <Link {...stockLink("SPY")}>SPY</Link>.
export function stockLink(symbol: string) {
  return { to: "/$tab/$section", params: { tab: "stocks", section: symbol.toUpperCase() } } as const;
}
