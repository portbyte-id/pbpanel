import * as React from "react"
import { Slot } from "@radix-ui/react-slot"
import { cva, type VariantProps } from "class-variance-authority"

import { cn } from "@/lib/utils"

const buttonVariants = cva(
  // Ingot UI (Loopo): pill buttons on a graphite gradient; icon-only buttons are soft squares.
  "inline-flex items-center justify-center gap-1.5 whitespace-nowrap rounded-full text-sm font-medium tracking-[-0.01em] transition-[background,box-shadow,transform,color] duration-150 ease-out active:scale-[0.98] disabled:pointer-events-none disabled:opacity-45 [&_svg]:pointer-events-none [&_svg:not([class*='size-'])]:size-4 shrink-0 [&_svg]:shrink-0 outline-none focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring",
  {
    variants: {
      variant: {
        default: "text-fu-on-solid shadow-fu-button [background:var(--fu-primary-grad)] hover:brightness-110",
        destructive: "bg-destructive text-destructive-foreground hover:brightness-105",
        outline: "border border-fu-line-strong bg-fu-surface text-fu-ink hover:bg-fu-hover",
        secondary: "bg-fu-hover text-fu-ink hover:bg-fu-line",
        ghost: "text-fu-body hover:bg-fu-hover hover:text-fu-ink",
        link: "text-fu-accent-text underline-offset-4 hover:underline",
      },
      size: {
        // On a touch screen (`pointer-coarse`) every size grows to a 40px target
        // minimum; mouse users keep the compact desktop sizes.
        default: "h-9 px-4 has-[>svg]:px-3 pointer-coarse:h-10",
        sm: "h-8 gap-1.5 px-3 text-[13px] has-[>svg]:px-2.5 pointer-coarse:h-10",
        lg: "h-11 px-5 text-[15px] has-[>svg]:px-4 pointer-coarse:h-11",
        icon: "size-9 rounded-fu-sm pointer-coarse:size-10",
        "icon-sm": "size-8 rounded-fu-sm pointer-coarse:size-10",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  },
)

function Button({
  className,
  variant,
  size,
  asChild = false,
  ...props
}: React.ComponentProps<"button"> &
  VariantProps<typeof buttonVariants> & {
    asChild?: boolean
  }) {
  const Comp = asChild ? Slot : "button"

  return (
    <Comp
      data-slot="button"
      className={cn(buttonVariants({ variant, size, className }))}
      {...props}
    />
  )
}

export { Button, buttonVariants }
