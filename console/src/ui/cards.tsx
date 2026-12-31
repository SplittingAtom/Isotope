import { Fieldset } from "@base-ui/react/fieldset";
import { Radio } from "@base-ui/react/radio";
import { RadioGroup } from "@base-ui/react/radio-group";
import type { Option } from "./field";

/** A choice between few things that need a word of explanation each. */
export function Cards({ label, options, value, onChange, disabled }: { label: string; options: Option[]; value: string; onChange: (value: string) => void; disabled?: boolean }) {
  return (
    <Fieldset.Root render={<RadioGroup value={value} onValueChange={onChange} disabled={disabled} />} className="flex flex-col gap-1.5">
      <Fieldset.Legend className="text-sm font-medium">{label}</Fieldset.Legend>
      <div className="grid gap-3 sm:grid-cols-2">
        {options.map(({ value, label, about }) => (
          <Radio.Root
            key={value}
            value={value}
            aria-label={label}
            className="cursor-pointer rounded-lg border border-input bg-card p-3 text-left transition-colors duration-150 hover:border-primary data-checked:border-primary data-checked:bg-accent data-disabled:cursor-not-allowed data-disabled:opacity-60"
          >
            <span className="block text-sm font-medium">{label}</span>
            {about && <span className="mt-0.5 block text-xs text-pretty text-muted-foreground">{about}</span>}
          </Radio.Root>
        ))}
      </div>
    </Fieldset.Root>
  );
}
