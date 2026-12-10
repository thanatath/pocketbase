/**
 * Opens a modal to create (or update if `script` is set) a cron script.
 */
export function openCronScriptModal(script = null, onsave = null) {
    app.store.errors = null; // reset

    const modal = cronScriptModal(script, onsave);
    document.body.appendChild(modal);
    app.modals.open(modal);
}

function cronScriptModal(script, onsave) {
    const uniqueId = "cron_script_" + app.utils.randomString();
    const isNew = !script;

    const data = store({
        id: script?.id || "",
        expression: script?.expression || "",
        script: script?.script || "",
        enabled: script ? script.enabled : true,
        isSaving: false,
    });

    const serialize = () => JSON.stringify([data.id, data.expression, data.script, data.enabled]);
    const initial = serialize();

    async function save() {
        if (data.isSaving) {
            return;
        }

        data.isSaving = true;

        try {
            await app.pb.send("/api/cron-scripts" + (isNew ? "" : "/" + encodeURIComponent(data.id)), {
                method: isNew ? "POST" : "PUT",
                requestKey: uniqueId,
                body: {
                    id: data.id,
                    expression: data.expression.trim(),
                    script: data.script,
                    enabled: data.enabled,
                },
            });

            app.toasts.success(`Successfully saved "${data.id}".`);
            onsave?.();
            app.modals.close(modal, true);
        } catch (err) {
            app.checkApiError(err);
        }

        data.isSaving = false;
    }

    const modal = t.div(
        {
            pbEvent: "cronScriptModal",
            className: "modal popup lg",
            onbeforeclose: (el, forceClosed) => {
                if (forceClosed) {
                    return true;
                }

                if (data.isSaving) {
                    return false;
                }

                if (serialize() == initial) {
                    return true;
                }

                return new Promise((resolve) => {
                    app.modals.confirm(
                        "You have unsaved changes. Do you really want to discard them?",
                        () => resolve(true),
                        () => resolve(false),
                    );
                });
            },
            onafterclose: (el) => el?.remove(),
        },
        t.header({ className: "modal-header" }, t.h6({ className: "modal-title" }, isNew ? "New cron" : "Edit cron")),
        t.form(
            {
                id: uniqueId,
                className: "modal-content",
                autocomplete: "off",
                inert: () => data.isSaving,
                onsubmit: (e) => {
                    e.preventDefault();
                    save();
                },
            },
            t.div(
                { className: "grid sm" },
                t.div(
                    { className: "col-lg-6" },
                    t.div(
                        { className: "field" },
                        t.label({ htmlFor: uniqueId + "_id" }, "Id"),
                        t.input({
                            id: uniqueId + "_id",
                            name: "id",
                            type: "text",
                            required: true,
                            disabled: !isNew,
                            pattern: "[A-Za-z0-9_\\-]+",
                            placeholder: "e.g. clean_old_logs",
                            value: () => data.id,
                            oninput: (e) => (data.id = e.target.value),
                        }),
                    ),
                ),
                t.div(
                    { className: "col-lg-6" },
                    t.div(
                        { className: "field" },
                        t.label({ htmlFor: uniqueId + "_expression" }, "Cron expression (UTC)"),
                        t.input({
                            id: uniqueId + "_expression",
                            name: "expression",
                            type: "text",
                            className: "txt-code",
                            required: true,
                            placeholder: "e.g. 0 20 * * *",
                            value: () => data.expression,
                            oninput: (e) => (data.expression = e.target.value),
                        }),
                    ),
                    t.div({ className: "field-help" }, "Thai time minus 7 hours, e.g. 03:00 Thai = 0 20 * * *"),
                ),
                t.div(
                    { className: "col-lg-12" },
                    t.div(
                        { className: "field" },
                        t.label({ htmlFor: uniqueId + "_script" }, "Script (JavaScript)"),
                        app.components.codeEditor({
                            id: uniqueId + "_script",
                            name: "script",
                            language: "js",
                            required: true,
                            placeholder: `$app.db().newQuery("DELETE FROM logging WHERE created < date('now', '-90 days')").execute()`,
                            value: () => data.script,
                            oninput: (val) => (data.script = val),
                        }),
                    ),
                    t.div(
                        { className: "field-help" },
                        "Write only the code to run, without cronAdd(). Use $app.logger().info(\"...\") to write in Logs. $os is not available.",
                    ),
                ),
                t.div(
                    { className: "col-lg-12" },
                    t.div(
                        { className: "field" },
                        t.input({
                            id: uniqueId + "_enabled",
                            name: "enabled",
                            type: "checkbox",
                            className: "switch",
                            checked: () => data.enabled,
                            onchange: (e) => (data.enabled = e.target.checked),
                        }),
                        t.label({ htmlFor: uniqueId + "_enabled" }, "Enabled"),
                    ),
                ),
            ),
        ),
        t.footer(
            { className: "modal-footer" },
            t.button(
                {
                    type: "button",
                    className: "btn transparent m-r-auto",
                    disabled: () => data.isSaving,
                    onclick: () => app.modals.close(modal),
                },
                t.span({ className: "txt" }, "Cancel"),
            ),
            t.button(
                {
                    "html-form": uniqueId,
                    type: "submit",
                    className: () => `btn ${data.isSaving ? "loading" : ""}`,
                    disabled: () => data.isSaving,
                },
                t.span({ className: "txt" }, "Save"),
            ),
        ),
    );

    return modal;
}
