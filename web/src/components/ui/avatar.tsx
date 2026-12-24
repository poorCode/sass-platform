import { Avatar, cn } from "@heroui/react";
import { AVATAR_TONE_GRADIENT, type AvatarTone } from "@/lib/avatarTone";

export { AVATAR_TONE_GRADIENT, type AvatarTone };

export type InitialsAvatarProps = {
  /** Initials shown inside the avatar, e.g. "KM". */
  initials: string;
  /**
   * Tone gradient family for the initials (tables). Omit for the 36px
   * accent-soft avatar used by the Sidebar User Block.
   */
  tone?: AvatarTone;
  /** Extra class on the avatar root (e.g. a size override). */
  className?: string;
};

/**
 * Initials-only avatar primitive. With a `tone` it renders 32px initials on
 * that tone's gradient (tables); without one it renders the 36px accent-soft
 * initials avatar (Sidebar User Block).
 */
export function InitialsAvatar({ initials, tone, className }: InitialsAvatarProps) {
  if (tone === undefined) {
    return (
      <Avatar variant="soft" color="accent" className={cn("size-9 shrink-0", className)}>
        <Avatar.Fallback>{initials}</Avatar.Fallback>
      </Avatar>
    );
  }

  return (
    <Avatar className={cn("size-8 shrink-0 rounded-full", className)}>
      <Avatar.Fallback
        className="text-xs font-semibold text-white"
        style={{ backgroundImage: AVATAR_TONE_GRADIENT[tone] }}
      >
        {initials}
      </Avatar.Fallback>
    </Avatar>
  );
}
