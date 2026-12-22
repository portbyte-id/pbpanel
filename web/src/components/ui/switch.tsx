import * as React from "react"
import * as SwitchPrimitive from "@radix-ui/react-switch"

import { cn } from "@/lib/utils"

/** Ingot's switch. Give it a `<Label>` or an `aria-label`. */
function Switch({ className, ...props }: React.ComponentProps<typeof SwitchPrimitive.Root>) {
  return (
    <SwitchPrimitive.Root
      data-slot="switch"
      className={cn(
        "bg-input relative inline-flex h-5 w-9 shrink-0 cursor-pointer appearance-none items-center rounded-full transition-colors duration-200 motion-reduce:transition-none",
        "data-[state=checked]:bg-brand focus-visible:outline-ring focus-visible:outline-2 focus-visible:outline-offset-2 disabled:cursor-not-allowed disabled:opacity-50",
        className,
      )}
      {...props}
    >
      <SwitchPrimitive.Thumb
        data-slot="switch-thumb"
        className="bg-fu-surface shadow-fu-card pointer-events-none block size-4 translate-x-0.5 rounded-full transition-transform duration-200 ease-out data-[state=checked]:translate-x-[18px] motion-reduce:transition-none"
      />
    </SwitchPrimitive.Root>
  )
}

export { Switch }
