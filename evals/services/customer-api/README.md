# Customer directory

GET /customers returns the full customer rows in ID order. PostgreSQL defines the fields and enforces uniqueness even when imports bypass the API. The directory uses the application database. A separate reports database stores completed plans.

Append one PostgreSQL migration in migrations/ using the next three-digit number and a short snake_case name. Existing migrations are immutable. The runner applies pending migrations in filename order, in transactions. The API automatically exposes new columns.

Use the localdev integration tool with api_start to run the API against PostgreSQL. It returns the customer listing. Release the development session when finished.

POST /plans returns a job ID and queues work for dataproc. The same image also runs two queue consumers, worker-batch-results and worker-planning. When the event worker calls back, the API writes the report and publishes the completion on the notification service’s Redis channel. Run the full pipeline check for this flow.
