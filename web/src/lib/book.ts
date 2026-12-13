// The paper book Home and Portfolio show. The terminal app keeps one book for
// both: the one it was started with (--book), else the first, until
// Portfolio's n key picks the next. Here a page whose URL names a book
// (?book=<id>) shows it, and the app remembers it until the page is loaded
// again, so a page whose URL names none shows the book last named. Home,
// Paper book, Fills, Deposits and the book's actions all ask this, so the
// book shown is the book acted on.

let remembered: string | undefined;

/** shownBook is the book a page shows: the one its URL names, which is then
 * remembered, else the one last named. Undefined means the first book the
 * service lists. */
export function shownBook(inURL: string | undefined): string | undefined {
  if (inURL) remembered = inURL;
  return remembered;
}

/** forgetBook goes back to the first book, as a page load does. Tests call it
 * so that one test's book is not the next one's. */
export function forgetBook() {
  remembered = undefined;
}
