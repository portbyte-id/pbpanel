import * as React from "react"

import { cn } from "@/lib/utils"

function Input({ className, type, ...props }: React.ComponentProps<"input">) {
  return (
    <input
      type={type}
      data-slot="input"
      className={cn(
        "border-input bg-card text-foreground flex h-9 w-full min-w-0 rounded-fu-sm border px-3 py-1 text-sm pointer-coarse:h-10 pointer-coarse:text-base transition-[border-color,box-shadow] duration-150 outline-none",
        "file:text-foreground placeholder:text-fu-faint selection:bg-primary selection:text-primary-foreground file:inline-flex file:h-7 file:border-0 file:bg-transparent file:text-sm file:font-medium",
        "focus-visible:border-ring focus-visible:shadow-[0_0_0_3px_color-mix(in_srgb,var(--fu-accent)_14%,transparent)]",
        "aria-invalid:border-destructive aria-invalid:shadow-[0_0_0_3px_color-mix(in_srgb,var(--fu-negative)_14%,transparent)]",
        "disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50",
        className,
      )}
      {...props}
    />
  )
}

export { Input }
