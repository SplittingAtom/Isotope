import { Field as Base } from "@base-ui/react/field";
import { Select } from "@base-ui/react/select";
import { Switch as BaseSwitch } from "@base-ui/react/switch";
import { Check, ChevronsUpDown } from "lucide-react";
import type { ComponentProps, ReactNode } from "react";
import { cn } from "../lib/cn";

export const inputStyle = "h-9 w-full rounded-md border border-input bg-card px-3 text-sm placeholder:text-muted-foreground disabled:cursor-not-allowed disabled:opacity-60 data-invalid:border-destructive";

interface FieldProps {
  label: string;
  hint?: ReactNode;
  /** What is wrong with it, in the API's words. */
  error?: string;
  children: ReactNode;
  className?: string;
}

/** A label, one control, and what there is to say about it. */
export function Field({ label, hint, error, children, className }: FieldProps) {
  return (
    <Base.Root invalid={!!error} className={cn("flex flex-col gap-1.5", className)}>
      <Base.Label className="text-sm font-medium">{label}</Base.Label>
      {children}
      {hint && <Base.Description className="text-xs text-pretty text-muted-foreground">{hint}</Base.Description>}
      <Base.Error match={!!error} className="text-xs text-pretty text-destructive">
        {error}
      </Base.Error>
    </Base.Root>
  );
}

/** A text input. It belongs in a Field. */
export function Input({ className, ...rest }: Omit<ComponentProps<typeof Base.Control>, "className"> & { className?: string }) {
  return <Base.Control className={cn(inputStyle, className)} autoComplete="off" spellCheck={false} {...rest} />;
}

export interface Option {
  value: string;
  label: string;
  /** More about it, shown in the list. */
  about?: string;
}

/** A choice from a list. It belongs in a Field. */
export function Choice({ options, value, onChange, disabled }: { options: Option[]; value: string; onChange: (value: string) => void; disabled?: boolean }) {
  return (
    <Select.Root items={options} value={value || null} onValueChange={(next) => next !== null && onChange(next)} disabled={disabled}>
      <Select.Trigger className={cn(inputStyle, "flex cursor-pointer items-center justify-between gap-2")}>
        <Select.Value className="truncate" placeholder="Choose" />
        <Select.Icon>
          <ChevronsUpDown aria-hidden className="size-4 text-muted-foreground" />
        </Select.Icon>
      </Select.Trigger>
      <Select.Portal>
        <Select.Positioner sideOffset={6} alignItemWithTrigger={false} className="z-60">
          <Select.Popup className="popup max-h-80 min-w-(--anchor-width) overflow-y-auto rounded-lg border bg-popover p-1 shadow-lg outline-none">
            <Select.List>
              {options.map(({ value, label, about }) => (
                <Select.Item key={value} value={value} className="group flex cursor-default gap-2 rounded-md px-2.5 py-1.5 text-sm outline-none data-highlighted:bg-accent data-highlighted:text-accent-foreground">
                  <span className="mt-0.5 size-4">
                    <Select.ItemIndicator>
                      <Check aria-hidden className="size-4" />
                    </Select.ItemIndicator>
                  </span>
                  <span>
                    <Select.ItemText>{label}</Select.ItemText>
                    {about && <span className="block text-xs text-muted-foreground group-data-highlighted:text-accent-foreground">{about}</span>}
                  </span>
                </Select.Item>
              ))}
            </Select.List>
          </Select.Popup>
        </Select.Positioner>
      </Select.Portal>
    </Select.Root>
  );
}

/** Something that is on or off, with its label beside it. */
export function Switch({ label, hint, checked, onChange, disabled }: { label: string; hint?: ReactNode; checked: boolean; onChange: (on: boolean) => void; disabled?: boolean }) {
  return (
    <Base.Root className="flex items-start gap-3">
      <BaseSwitch.Root
        checked={checked}
        onCheckedChange={onChange}
        disabled={disabled}
        className="mt-0.5 flex h-5 w-9 shrink-0 cursor-pointer rounded-full bg-input p-0.5 transition-colors duration-150 data-checked:bg-primary data-disabled:cursor-not-allowed data-disabled:opacity-60"
      >
        <BaseSwitch.Thumb className="size-4 rounded-full bg-card transition-transform duration-150 data-checked:translate-x-4" />
      </BaseSwitch.Root>
      <div>
        <Base.Label className="cursor-pointer text-sm font-medium">{label}</Base.Label>
        {hint && <Base.Description className="mt-0.5 text-xs text-pretty text-muted-foreground">{hint}</Base.Description>}
      </div>
    </Base.Root>
  );
}

/** A text of several lines, with its label. */
export function Lines({ label, hint, error, value, onChange, disabled, rows = 3 }: { label: string; hint?: ReactNode; error?: string; value: string; onChange: (value: string) => void; disabled?: boolean; rows?: number }) {
  return (
    <Field label={label} hint={hint} error={error}>
      <Base.Control
        render={<textarea rows={rows} />}
        value={value}
        onValueChange={onChange}
        disabled={disabled}
        spellCheck={false}
        className="w-full rounded-md border border-input bg-card px-3 py-2 text-sm disabled:cursor-not-allowed disabled:opacity-60 data-invalid:border-destructive"
      />
    </Field>
  );
}
