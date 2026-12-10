window.app = window.app || {};
window.app.components = window.app.components || {};

const tzName = "Asia/Bangkok";

// UTC date string -> "YYYY-MM-DD HH:mm:ss.nnn" in Thai time (display only)
function toThaiDatetime(value) {
    return new Date(value.replace(" ", "T"))
        .toLocaleString("sv-SE", {
            timeZone: tzName,
            year: "numeric",
            month: "2-digit",
            day: "2-digit",
            hour: "2-digit",
            minute: "2-digit",
            second: "2-digit",
            fractionalSecondDigits: 3,
        })
        .replace(",", ".");
}

window.app.components.formattedDate = function(propsArg = {}) {
    const props = store({
        rid: undefined,
        id: undefined,
        hidden: undefined,
        value: "",
        short: false,
    });

    const watchers = app.utils.extendStore(props, propsArg);

    return t.div(
        {
            rid: props.rid,
            id: () => props.id,
            hidden: () => props.hidden,
            ariaDescription: app.attrs.tooltip(() => {
                if (props.short && !!props.value) {
                    return toThaiDatetime(props.value) + "\n" + tzName;
                }

                return null;
            }),
            "html-class": "formatted-date",
            className: () => `formatted-date ${props.short ? "short" : "full"}`,
            onunmount: () => {
                watchers.forEach((w) => w?.unwatch());
            },
        },
        () => {
            if (!props.value) {
                return t.span({ className: "missing-value" });
            }

            if (props.short) {
                const parts = toThaiDatetime(props.value).split(" ");
                return [
                    t.span({ className: "primary-date" }, parts[0]),
                    t.span({ className: "secondary-date" }, parts[1]),
                ];
            }

            return [
                t.span({ className: "primary-date" }, toThaiDatetime(props.value)),
                t.span({ className: "secondary-date" }, props.value),
            ];
        },
    );
};
