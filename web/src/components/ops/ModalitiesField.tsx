"use client";

import { Checkbox } from "@heroui/react";
import { MODALITY_OPTIONS } from "@/lib/opsModel";

/** Multi-select modality checkboxes used by the model create/edit forms. */
export function ModalitiesField({
  value,
  onChange,
  error,
  isDisabled = false,
}: {
  value: string[];
  onChange: (next: string[]) => void;
  error?: string | null;
  isDisabled?: boolean;
}) {
  const toggle = (modality: string, selected: boolean) => {
    if (selected) {
      onChange([...value.filter((v) => v !== modality), modality]);
    } else {
      onChange(value.filter((v) => v !== modality));
    }
  };

  return (
    <fieldset className="flex flex-col gap-2">
      <legend className="mb-1 text-sm font-medium text-foreground">
        模态 <span className="text-danger">*</span>
      </legend>
      <div className="flex flex-wrap gap-x-5 gap-y-2">
        {MODALITY_OPTIONS.map((option) => (
          <Checkbox
            key={option.value}
            id={`modality-${option.value}`}
            name="modalities"
            value={option.value}
            isSelected={value.includes(option.value)}
            isDisabled={isDisabled}
            onChange={(selected: boolean) => toggle(option.value, selected)}
          >
            <Checkbox.Content>
              <Checkbox.Control>
                <Checkbox.Indicator />
              </Checkbox.Control>
              {option.label}
            </Checkbox.Content>
          </Checkbox>
        ))}
      </div>
      {error ? (
        <p role="alert" className="text-xs text-danger">
          {error}
        </p>
      ) : null}
    </fieldset>
  );
}
