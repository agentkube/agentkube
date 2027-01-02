/**
 * True while a confirmation (AlertDialog) is on screen.
 *
 * The resource lists clear the selection on a click outside the table. They must
 * not do that while a confirmation is open, because the confirmed action still
 * needs the selection. The dialog is drawn outside the page, so it is found by role.
 */
export const isConfirmationOpen = (): boolean =>
  document.querySelector('[role="alertdialog"]') !== null;
