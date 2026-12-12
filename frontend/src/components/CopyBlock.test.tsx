import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";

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

test("updates the same status region on failure and successful retry", async () => {
  const retry = Promise.withResolvers<void>();
  const writeText = vi.fn().mockRejectedValueOnce(new Error("Clipboard permission denied"));
  writeText.mockReturnValueOnce(retry.promise);
  vi.stubGlobal("navigator", Object.create(navigator, { clipboard: { value: { writeText } } }));
  render(<CopyBlock value={value} />);
  const status = screen.getByRole("status");
  expect(status).toBeEmptyDOMElement();

  fireEvent.click(screen.getByRole("button", { name: "Copy" }));
  await waitFor(() => expect(status).toHaveTextContent(failureMessage));
  expect(screen.getByRole("status")).toBe(status);

  fireEvent.click(screen.getByRole("button", { name: "Copy" }));
  expect(status).toBeEmptyDOMElement();
  expect(screen.queryByRole("button", { name: "Copied" })).not.toBeInTheDocument();

  retry.resolve();
  expect(await screen.findByRole("button", { name: "Copied" })).toBeVisible();
  expect(writeText).toHaveBeenLastCalledWith(value);
  expect(screen.getByRole("status")).toBe(status);
  expect(status).toBeEmptyDOMElement();
});

test("keeps newer copy feedback when an earlier write fails", async () => {
  const earlierWrite = Promise.withResolvers<void>();
  const writeText = vi.fn().mockReturnValueOnce(earlierWrite.promise);
  writeText.mockResolvedValueOnce(undefined);
  vi.stubGlobal("navigator", Object.create(navigator, { clipboard: { value: { writeText } } }));
  render(<CopyBlock value={value} />);

  const copyButton = screen.getByRole("button", { name: "Copy" });
  fireEvent.click(copyButton);
  fireEvent.click(copyButton);
  expect(await screen.findByRole("button", { name: "Copied" })).toBeVisible();

  await act(async () => {
    earlierWrite.reject(new Error("Clipboard permission denied"));
  });

  expect(screen.getByRole("button", { name: "Copied" })).toBeVisible();
  expect(screen.getByRole("status")).toBeEmptyDOMElement();
});
