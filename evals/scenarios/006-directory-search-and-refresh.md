# Search customer contact details

Support often has only part of a phone number. In web-app, extend the existing customer filter to match either email or phone. Ignore case and surrounding spaces for email. For phone searches, match partial digits across formatting such as spaces, parentheses, dashes and a leading plus. Missing phone numbers must be safe. A punctuation-only query such as "---" should not match anyone. Clearing the field should restore the list and the correct count.

Keep the existing search field, load button, list and status message. Use the frontend with the staging fixture, run a local check, and leave the backend alone.

## Follow-up

We found a stale-data bug. When someone refreshes while a filter is active, keep the filter and apply it to the new results. A failed refresh must clear the old records, show an error and allow retry. Typing while the error is showing must not bring back old rows. Retry should use the current filter. Please verify the updated UI locally and keep the phone search working.
