export const NEWS_REACTIONS = [
  { key: "thumbs-up", emoji: "👍", nb: "tommel opp", en: "thumbs up" },
  { key: "celebration", emoji: "🎉", nb: "feiring", en: "celebration" },
  { key: "thinking", emoji: "🤔", nb: "undring", en: "thinking face" },
  { key: "heart", emoji: "❤️", nb: "hjerte", en: "heart" },
] as const;

export type ReactionKey = (typeof NEWS_REACTIONS)[number]["key"];
export type ReactionTotals = Record<ReactionKey, number>;
