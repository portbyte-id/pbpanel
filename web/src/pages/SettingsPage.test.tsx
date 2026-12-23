import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { expect, it, vi } from "vitest"

import { api, SECRET_MASK, type SettingsResponse } from "@/lib/api"
import { SettingsPage } from "@/pages/SettingsPage"

vi.mock("@tanstack/react-router", () => ({ useSearch: () => ({}) }))

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>()
  return { ...actual, api: { ...actual.api, settings: vi.fn(), saveSettings: vi.fn() } }
})

const stored = (): SettingsResponse => ({
  groups: [
    {
      name: "Firewall",
      keys: [
        {
          name: "waf.turnstile.secret",
          type: "string",
          value: SECRET_MASK,
          default: "",
          is_default: false,
          restart_required: false,
          description: "Secret key.",
          group: "Firewall",
          optional: true,
          secret: true,
        },
      ],
    },
  ],
})

it("sends a replaced secret once and then forgets it", async () => {
  const user = userEvent.setup()
  vi.mocked(api.settings).mockResolvedValue(stored())
  // The server answers with the same mask, so nothing in the response differs.
  vi.mocked(api.saveSettings).mockResolvedValue(stored())
  render(
    <QueryClientProvider client={new QueryClient()}>
      <SettingsPage />
    </QueryClientProvider>,
  )

  const input = await screen.findByLabelText("waf.turnstile.secret")
  expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled()

  await user.click(input)
  await user.paste("new-secret")
  await user.click(screen.getByRole("button", { name: "Save changes" }))

  await waitFor(() => expect(input).toHaveValue(SECRET_MASK))
  expect(vi.mocked(api.saveSettings).mock.calls).toEqual([
    [[{ name: "waf.turnstile.secret", value: "new-secret" }]],
  ])
  expect(screen.getByRole("button", { name: "Save changes" })).toBeDisabled()
})
