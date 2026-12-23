export async function customers() {
  const response = await fetch("/api/customers")
  if (response.status === 409) throw Error("Another workspace owns the API. Start the API in this workspace first.")
  if (!response.ok) throw Error("Cannot reach the selected API. Check its status and try again.")
  return response.json()
}
