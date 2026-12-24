/**
 * Initials-avatar colour families (the template never loads remote images, so
 * every avatar is initials on the matching gradient or accent-soft tint).
 */
export type AvatarTone =
  | "blue-light"
  | "sky"
  | "emerald"
  | "rose"
  | "indigo"
  | "green-dark";

/** Gradient backgrounds keyed by avatar tone family. */
export const AVATAR_TONE_GRADIENT: Record<AvatarTone, string> = {
  sky: "linear-gradient(135deg, #b7e9ee 0%, #5696e7 100%)",
  "blue-light": "linear-gradient(135deg, #dbeaf3 0%, #8fa8ec 100%)",
  rose: "linear-gradient(135deg, #e9b4dd 0%, #de4f86 100%)",
  emerald: "linear-gradient(135deg, #c3eed8 0%, #4fae8c 100%)",
  indigo: "linear-gradient(135deg, #cab7ec 0%, #8f6fe0 100%)",
  "green-dark": "linear-gradient(135deg, #9dd4b9 0%, #4f9c7e 100%)",
};
