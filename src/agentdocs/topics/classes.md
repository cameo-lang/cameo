# Classes: typed fields and `with`

A class declares its fields with their types. `new` takes them by name
when the class has no `initialize`. A method that would change the
instance returns a changed copy with `with`, and the caller assigns it.

```ruby
class Order
  string :customer
  list :items, of: :string
  int :total_cents, default: 0

  def add(item, cents)
    with(items: items + [item], total_cents: total_cents + cents)
  end

  def to_s
    "#{customer}: #{items.join(", ")} (#{format("%.2f", total_cents / 100.0)})"
  end
end

order = Order.new(customer: "Ada", items: [])
order = order.add("tea", 350).add("cake", 500)
puts order                 # Ada: tea, cake (8.50)
```

The field types are `int`, `float`, `string`, `bool`, `bytes`, protobuf's
sized numbers (`int32`, `uint64`, …), `list` and `set` with `of:`, `map`,
`ref :name, OtherClass` and `enum`. A wrong type raises `TypeError`.
`attr :name, type: Name` declares a field by its class, or by the class's
name in a string (`type: "Shop::Item"`); `type: String`, `Integer` or
`Float` is a scalar field. `with` also takes a block that gets the
instance and returns the changes, for a field deep inside:

```ruby
class Name
  string :value
end

class User
  attr :name, type: Name
end

user = User.new(name: Name.new(value: " ada "))
fixed = user.with { |u| { name: u.name.with(value: u.name.value.strip) } }
p fixed.name.value         # "ada"
```

Inside `initialize`, set a field with `self.x = v`. Every object is a
protobuf message: `cameo proto script.cameo` prints the `.proto` files of
a script's classes.

## Reading a method's parameters

cameo has no method objects (`instance_method` is left out).
`Cameo::Reflect.on_method(klass, name)` returns a `MethodSpec` of a method
a script defined: `name`, `owner`, `parameters` as Ruby's
`UnboundMethod#parameters` gives them, `arg_names`, `kw_names` and
`defaults`, each default evaluated by the call. A default that reads a
parameter, or that calls a method of the receiver, is left out. A
`MethodSpec` is not carried across a pause.

```ruby
class Items
  def list(id, state: "open", full: false) = nil
end

spec = Cameo::Reflect.on_method(Items, :list)
p spec.parameters   # [[:req, :id], [:key, :state], [:key, :full]]
p spec.arg_names    # [:id]
p spec.kw_names     # [:state, :full]
p spec.defaults     # {state: "open", full: false}
```
