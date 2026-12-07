package tools

// ServerInstructions is sent to MCP clients when they connect. It tells the model how to
// present the links the file tools return.
const ServerInstructions = `File and folder results carry links the user can open in a browser where they are signed in to oCIS. Offer them whenever you mention an item:
- app_url (with app_name, for example OnlyOffice): opens the document directly in that app, such as the office editor. Offer it as "Open in <app_name>". It is only present for files an app can open.
- web_url: shows the item in oCIS Web. A folder opens; a file opens in oCIS's built-in viewer when there is one (images, PDFs) and is otherwise shown selected in its folder, where the user can download it. Offer it as "Open in oCIS", alongside app_url when both exist.
Neither link downloads a file by itself or shares it with anyone, and both only work for users who may already see the item. Never present the WebDAV "path" field as a link: it does not open in a browser.`
