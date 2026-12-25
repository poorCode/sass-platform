"use client";

import { useId, type ReactNode } from "react";
import { Description, FieldError, Input, Label, TextArea, TextField, cn } from "@heroui/react";

export type FormFieldProps = {
  /** Field label shown above the control. */
  label: ReactNode;
  /** Input name attribute. */
  name?: string;
  /** Controlled value. */
  value: string;
  onValueChange: (value: string) => void;
  /** HTML input type (text, email, password, ...); ignored when multiline. */
  type?: "text" | "email" | "password" | "search" | "url" | "tel";
  /** Render a multi-line textarea instead of an input. */
  multiline?: boolean;
  placeholder?: string;
  /** Helper text under the control. */
  description?: ReactNode;
  /** Server or client validation error; marks the control invalid. */
  error?: string | null;
  isRequired?: boolean;
  isDisabled?: boolean;
  autoComplete?: string;
  className?: string;
  /** Extra content rendered after the error text (e.g. a request id). */
  footer?: ReactNode;
};

/**
 * Controlled form-field primitive (docs/architecture/console-ia.md §6):
 * wraps HeroUI v3 `TextField` + `Label` + `Input`/`TextArea` + `Description`
 * + `FieldError` behind a simple controlled `value` / `onValueChange` API and
 * an explicit `error` string for server-returned errors.
 */
export function FormField({
  label,
  name,
  value,
  onValueChange,
  type = "text",
  multiline = false,
  placeholder,
  description,
  error,
  isRequired = false,
  isDisabled = false,
  autoComplete,
  className,
  footer,
}: FormFieldProps) {
  const id = useId();
  const errorId = `${id}-error`;
  const invalid = Boolean(error);

  return (
    <TextField
      name={name}
      value={value}
      onChange={onValueChange}
      isInvalid={invalid}
      isRequired={isRequired}
      isDisabled={isDisabled}
      className={cn("w-full", className)}
    >
      <Label htmlFor={id}>{label}</Label>
      {multiline ? (
        <TextArea
          id={id}
          placeholder={placeholder}
          aria-invalid={invalid || undefined}
          aria-describedby={invalid ? errorId : undefined}
        />
      ) : (
        <Input
          id={id}
          type={type}
          placeholder={placeholder}
          autoComplete={autoComplete}
          aria-invalid={invalid || undefined}
          aria-describedby={invalid ? errorId : undefined}
        />
      )}
      {description ? <Description>{description}</Description> : null}
      {invalid ? (
        <FieldError id={errorId} className="text-xs text-danger">
          {error}
        </FieldError>
      ) : null}
      {footer}
    </TextField>
  );
}
