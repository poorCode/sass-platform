/**
 * Response types for the unauthenticated console auth flows
 * (docs/api/console-api.md §2.1): invitation preview, reset-token validation.
 */

export type InvitationPreview = {
  status: "pending" | "expired" | "revoked" | "accepted" | "invalid" | string;
  org_name: string;
  inviter: string;
  role: string;
  email: string;
  has_account: boolean;
  expires_at: string;
};

export type ResetTokenValidation = {
  valid: boolean;
};
