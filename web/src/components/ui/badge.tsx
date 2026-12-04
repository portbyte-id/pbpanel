import * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"

import { cn } from "@/lib/utils"

const badgeVariants = cva(
  "inline-flex items-center justify-center gap-1 rounded-full border px-2.5 py-px text-xs leading-5 font-medium whitespace-nowrap [&>svg]:size-3",
  {
    variants: {
      variant: {
        default: "border-transparent bg-primary text-primary-foreground",
        secondary: "border-fu-line bg-fu-hover text-fu-body",
        outline: "border-fu-line-strong text-foreground",
        destructive: "border-transparent bg-fu-negative-soft text-fu-negative-text",
        // Soft tint with a text-tone colour: the tone colour is the text, which clears 4.5:1
        // on both card and muted surfaces.
        success: "border-transparent bg-fu-positive-soft text-fu-positive-text",
        warning: "border-transparent bg-fu-warning-soft text-fu-warning-text",
        info: "border-transparent bg-fu-accent-soft text-fu-accent-text",
      },
    },
    defaultVariants: {
      variant: "default",
    },
  },
)

function Badge({
  className,
  variant,
  ...props
}: React.ComponentProps<"span"> & VariantProps<typeof badgeVariants>) {
  return (
    <span data-slot="badge" className={cn(badgeVariants({ variant }), className)} {...props} />
  )
}

export { Badge, badgeVariants }
