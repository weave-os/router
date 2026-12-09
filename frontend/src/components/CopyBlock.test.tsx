import { fireEvent, render, screen } from "@testing-library/react";

import { CopyBlock } from "./CopyBlock";

const value = "example install command";
const failureMessage = "Couldn’t copy. Select the text and copy it manually.";

beforeEach(() => {
  vi.spyOn(console, "error").mockImplementation(() => {});
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

test("shows manual-copy instructions when the clipboard API is unavailable", async () => {
  vi.stubGlobal("navigator", Object.create(navigator, { clipboard: { value: undefined } }));
  render(<CopyBlock value={value} />);

  fireEvent.click(screen.getByRole("button", { name: "Copy" }));

  expect(await screen.findByRole("status")).toHaveTextContent(failureMessage);
  expect(screen.getByText(value)).toBeVisible();
});

test("clears manual-copy instructions and confirms a successful retry", async () => {
  const writeText = vi.fn().mockRejectedValueOnce(new Error("Clipboard permission denied"));
  writeText.mockResolvedValueOnce(undefined);
  vi.stubGlobal("navigator", Object.create(navigator, { clipboard: { value: { writeText } } }));
  render(<CopyBlock value={value} />);

  fireEvent.click(screen.getByRole("button", { name: "Copy" }));
  expect(await screen.findByRole("status")).toHaveTextContent(failureMessage);

  fireEvent.click(screen.getByRole("button", { name: "Copy" }));
  expect(await screen.findByRole("button", { name: "Copied" })).toBeVisible();
  expect(writeText).toHaveBeenLastCalledWith(value);
  expect(screen.queryByRole("status")).not.toBeInTheDocument();
});
