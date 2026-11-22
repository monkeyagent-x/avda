import { useId } from "react";
import { Button as BaseButton } from "@base-ui/react/button";
import { Input as BaseInput } from "@base-ui/react/input";
import { Checkbox as BaseCheckbox } from "@base-ui/react/checkbox";
import { Radio as BaseRadio } from "@base-ui/react/radio";
import { RadioGroup as BaseRadioGroup } from "@base-ui/react/radio-group";
import { Select as BaseSelect } from "@base-ui/react/select";

const focus = "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--focus)]";
type ButtonProps = Omit<BaseButton.Props, "className"> & { className?: string };
export function Button({ className = "", type = "button", ...props }: ButtonProps) {
  const textOnly = className.split(/\s+/).includes("text-button");
  const controlStyle = textOnly
    ? "ui-button inline-flex items-center justify-center gap-2 font-medium transition-colors"
    : "ui-button inline-flex min-h-10 items-center justify-center gap-2 rounded-lg border px-4 py-2 font-medium transition-colors";
  return <BaseButton type={type} className={`${controlStyle} disabled:cursor-not-allowed disabled:opacity-50 ${focus} ${className}`} {...props} />;
}
export function Input({ className = "", ...props }: BaseInput.Props) {
  return <BaseInput className={`ui-input min-w-0 rounded-lg border bg-white px-3.5 py-2.5 disabled:cursor-not-allowed disabled:opacity-60 ${focus} ${className}`} {...props} />;
}
export function Checkbox({ className = "", ...props }: BaseCheckbox.Root.Props) {
  return <BaseCheckbox.Root className={`ui-check inline-flex size-[18px] shrink-0 items-center justify-center rounded border bg-white text-white data-checked:border-[var(--accent)] data-checked:bg-[var(--accent)] data-disabled:cursor-not-allowed data-disabled:opacity-50 ${focus} ${className}`} {...props}>
    <BaseCheckbox.Indicator><svg viewBox="0 0 16 16" fill="none" width="14" height="14" aria-hidden="true"><path d="m3 8 3 3 7-7" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"/></svg></BaseCheckbox.Indicator>
  </BaseCheckbox.Root>;
}
export const RadioGroup = BaseRadioGroup;
export function Radio(props: BaseRadio.Root.Props) {
  return <BaseRadio.Root className={`ui-radio inline-flex size-[18px] shrink-0 items-center justify-center rounded-full border bg-white data-checked:border-[var(--accent)] data-disabled:cursor-not-allowed data-disabled:opacity-50 ${focus}`} {...props}>
    <BaseRadio.Indicator className="size-2.5 rounded-full bg-[var(--accent)]" />
  </BaseRadio.Root>;
}
export function Select({value,onValueChange,options,disabled,label}: {value:string;onValueChange:(value:string)=>void;options:{value:string;label:string}[];disabled?:boolean;label:string}) {
  const id = useId();
  return <BaseSelect.Root value={value} onValueChange={(next)=>{if(next !== null) onValueChange(next);}} items={options} disabled={disabled}>
    <BaseSelect.Trigger id={id} aria-label={label} className={`ui-select flex min-h-10 min-w-0 items-center justify-between gap-3 rounded-lg border bg-white px-3.5 py-2 text-left disabled:cursor-not-allowed disabled:opacity-50 ${focus}`}>
      <BaseSelect.Value /><BaseSelect.Icon><svg viewBox="0 0 16 16" fill="none" width="14" height="14" aria-hidden="true"><path d="m4 6 4 4 4-4" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round"/></svg></BaseSelect.Icon>
    </BaseSelect.Trigger>
    <BaseSelect.Portal><BaseSelect.Positioner sideOffset={6} alignItemWithTrigger={false} className="z-[100] outline-none">
      <BaseSelect.Popup className="max-h-[min(320px,var(--available-height))] min-w-[var(--anchor-width)] overflow-y-auto rounded-lg border border-[#e7e4dd] bg-white p-1.5 text-[#37352f] outline-none">
        <BaseSelect.List>{options.map(option=><BaseSelect.Item key={option.value} value={option.value} className="flex cursor-default items-center gap-2 rounded-md px-3 py-2 outline-none data-highlighted:bg-[#fbf2f4] data-selected:font-semibold"><BaseSelect.ItemText>{option.label}</BaseSelect.ItemText></BaseSelect.Item>)}</BaseSelect.List>
      </BaseSelect.Popup>
    </BaseSelect.Positioner></BaseSelect.Portal>
  </BaseSelect.Root>;
}
